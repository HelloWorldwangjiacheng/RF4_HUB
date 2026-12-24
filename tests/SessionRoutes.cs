using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CSharp;
using Microsoft.CodeAnalysis.CSharp.Syntax;
using Rf4Hub;
using static Scenarios;
using static System.IO.Path;

internal sealed partial class Offline
{
    private static string RouteId(string text) =>
        Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(text)))[..16];

    private sealed record Route(string Name, string Calls)
    {
        public string Key { get; } = RouteId(Name);
        public string Signature { get; } = RouteId(Calls);
    }

    private sealed class RouteArguments : CSharpSyntaxRewriter
    {
        public override SyntaxNode? VisitArgument(ArgumentSyntax node)
        {
            if (node.Parent is ArgumentListSyntax { Parent: InvocationExpressionSyntax } &&
                node.NameColon == null && node.RefKindKeyword.IsKind(SyntaxKind.None) &&
                node.Expression is ParenthesizedExpressionSyntax outer)
            {
                var value = outer.Expression;
                while (value is ParenthesizedExpressionSyntax inner) value = inner.Expression;
                if (value is IdentifierNameSyntax) return node.WithExpression(value);
            }
            return base.VisitArgument(node);
        }
    }

    private static string RouteCall(InvocationExpressionSyntax call) =>
        string.Join(' ', new RouteArguments().Visit(call)!.DescendantTokens().Select(t => t.Text));

    private static void CheckRouteCalls()
    {
        static string Call(string source) => RouteCall((InvocationExpressionSyntax)SyntaxFactory.ParseExpression(source));

        var original = Call("vault.Save(input, work)");
        Expect(original == Call("vault.Save((input), ((work)))") &&
            original != Call("vault.Load(input, work)") &&
            original != Call("vault.Save(work, input)") &&
            Call("vault.Save((a + b) * c)") != Call("vault.Save(a + b * c)") &&
            Call("vault.Save((a) + b)") != Call("vault.Save(a + b)") &&
            Call("vault.Save((input.Id))") != Call("vault.Save(input.Id)") &&
            Call("vault.Save(id: (input))") != Call("vault.Save(id: input)") &&
            Call("vault.Save(in (input))") != Call("vault.Save(in input)"),
            "route calls ignore redundant identifier parentheses but preserve meaningful changes");
    }

    private static IEnumerable<Route> SessionRoutes()
    {
        var assembly = typeof(Offline).Assembly;
        var methods = new Dictionary<string, MethodDeclarationSyntax>(StringComparer.Ordinal);
        foreach (var file in assembly.GetManifestResourceNames().Where(n => n.StartsWith("Routes.", StringComparison.Ordinal)))
        {
            using var reader = new StreamReader(assembly.GetManifestResourceStream(file)!);
            var root = CSharpSyntaxTree.ParseText(reader.ReadToEnd()).GetRoot();
            foreach (var method in root.DescendantNodes().OfType<MethodDeclarationSyntax>())
                methods.Add(method.Identifier.ValueText, method);
        }

        // An empty vault can reject two unrelated operations identically. Follow the
        // session helpers to the actual calls, including arguments such as Room's action.
        IEnumerable<string> Calls(SyntaxNode node, HashSet<string> visited)
        {
            foreach (var call in node.DescendantNodes().OfType<InvocationExpressionSyntax>())
            {
                if (call.Expression is IdentifierNameSyntax id && methods.TryGetValue(id.Identifier.ValueText, out var helper))
                {
                    if (id.Identifier.ValueText is "Reply" or "ReplyAsync") continue;
                    if (id.Identifier.ValueText != "Model" && visited.Add(id.Identifier.ValueText))
                        foreach (var nested in Calls(helper, visited)) yield return nested;
                }
                else if (call.Expression is not MemberAccessExpressionSyntax { Expression: IdentifierNameSyntax receiver } ||
                    receiver.Identifier.ValueText is not ("vault" or "Vault" or "File" or "Disk" or "UnifiedEntry")) continue;
                yield return RouteCall(call);
            }
        }

        foreach (var route in methods.Values.SelectMany(m => m.DescendantNodes().OfType<SwitchStatementSyntax>()))
        {
            if (route.Expression is not IdentifierNameSyntax { Identifier.ValueText: "action" }) continue;
            foreach (var section in route.Sections)
            foreach (var label in section.Labels)
            {
                if (label is DefaultSwitchLabelSyntax) continue;
                if (label is not CaseSwitchLabelSyntax { Value: LiteralExpressionSyntax { Token.Value: string name } })
                    throw new InvalidOperationException($"Unsupported command label: {label}");
                yield return new(name, string.Join("; ", Calls(section, [])));
            }
        }
    }

    private sealed record Outcome(string Signature, string Normal, string Cancelled);

    private static Dictionary<string, Outcome> CheckedSessionRoutes()
    {
        // Match by stable command ID, never file position. Validate the complete
        // set and the call signatures before executing even the first command.
        using var reader = new StreamReader(typeof(Offline).Assembly.GetManifestResourceStream("SessionOutcomes")!);
        var rows = new Dictionary<string, Outcome>(StringComparer.Ordinal);
        while (reader.ReadLine() is { } line)
        {
            var fields = line.Split(" | ");
            if (fields.Length is not (3 or 4) || fields.Any(string.IsNullOrWhiteSpace))
                throw new InvalidOperationException($"Invalid session outcome: {line}");
            if (!rows.TryAdd(fields[0], new(fields[1], fields[2], fields[^1])))
                throw new InvalidOperationException($"Duplicate session outcome: {fields[0]}");
        }

        var routes = SessionRoutes().OrderBy(r => r.Name, StringComparer.Ordinal).ToArray();
        var duplicate = routes.GroupBy(r => r.Name, StringComparer.Ordinal).FirstOrDefault(g => g.Count() > 1);
        if (duplicate != null) throw new InvalidOperationException($"Duplicate HubSession route: {duplicate.Key}");
        var expected = new Dictionary<string, Outcome>(StringComparer.Ordinal);
        foreach (var route in routes)
        {
            if (route.Calls.Length == 0 || !rows.Remove(route.Key, out var outcome))
                throw new InvalidOperationException($"Missing session route or outcome for {route.Name} ({route.Key}) " +
                    $"with signature {route.Signature} for {route.Calls}");
            if (outcome.Signature != route.Signature)
                throw new InvalidOperationException($"Check HubSession route {route.Name} ({route.Key}): " +
                    $"expected {outcome.Signature}, got {route.Signature} for {route.Calls}");
            expected.Add(route.Name, outcome);
        }
        if (rows.Count != 0) throw new InvalidOperationException($"Unused session outcomes: {string.Join(", ", rows.Keys)}");
        Expect(expected.Count > 0, "each HubSession route matches its recorded calls and outcome");
        return expected;
    }

    private async Task CheckSessionRoutes()
    {
        CheckRouteCalls();
        var expected = CheckedSessionRoutes();
        const string unsupported = "Faulted/HubError/此操作不受支持。";
        var input = JsonSerializer.SerializeToElement(new
        {
            id = "missing", path = "untrusted", page = 1, revision = "missing", themesLoaded = true
        });
        using var requests = new NoRequests();
        using var http = new HttpClient(requests);
        // The client search and distribution manifest also use the executable directory.
        // This suite runs serially. Give it a catalog-only application directory.
        var app = Combine(temp, "route-app");
        Disk.CopyTree(Vault.Catalog, Combine(app, "catalog"), new(internet: false), "stage catalog");
        const string baseKey = "APP_CONTEXT_BASE_DIRECTORY";
        var previousBase = AppContext.GetData(baseKey);
        var previous = UnifiedEntry.ComponentRoot;
        int count = 0;
        try
        {
            AppContext.SetData(baseKey, app + DirectorySeparatorChar);
            UnifiedEntry.ComponentRoot = app;
            Expect(AppContext.BaseDirectory == app + DirectorySeparatorChar && !File.Exists(UnifiedEntry.LoginPath),
                "session routes use a catalog-only application directory");
            foreach (var cancelled in new[] { false, true })
            {
                using var vault = new Vault(Combine(temp, $"routes-{cancelled}"), distributionRoot: app)
                {
                    FavoriteTestFolder = Directory.CreateDirectory(Combine(temp, $"favorites-{cancelled}")).FullName,
                    ServerFeed = http, ModFeed = http, RevisionFeed = http
                };
                vault.State.Preferences = vault.State.Preferences with { LocalResourcesOnly = true };
                var events = new List<string>();
                string Deny(string path) { events.Add("picked=" + path); throw new HubError("picker"); }
                var session = new HubSession(vault, Deny, "test", false, "");
                foreach (var name in expected.Keys.Append("unsupported").Append("State").Append(null))
                {
                    events.Clear();
                    if (name == "favoriteReset") File.WriteAllText(vault.FavoritePath, "fixture");
                    var token = new CancellationToken(cancelled);
                    var work = new Work(p => events.Add("progress=" + p.Stage), token, internet: false);
                    var task = session.Execute(name!, input, work);
                    var result = await SessionOutcome(task, token);
                    var actual = string.Join('/', new[] { task.Status.ToString(), result }.Concat(events));
                    var wanted = name != null && expected.TryGetValue(name, out var row)
                        ? (cancelled ? row.Cancelled : row.Normal) : unsupported;
                    // RestoreConnection checks for an active player before checking the absent worker.
                    if (name == "restoreConnection" && result == "HubError/请先退出游戏并等待连接关闭。" && PlayerPresent())
                        wanted = "Faulted/HubError/请先退出游戏并等待连接关闭。";
                    if (name == "favoriteReset" && File.Exists(vault.FavoritePath))
                        throw new InvalidOperationException("favoriteReset did not remove the isolated fixture");
                    if (actual != wanted)
                        throw new InvalidOperationException($"HubSession {name ?? "<null>"} ({RouteId(name ?? "")}, cancelled={cancelled}): " +
                            $"expected {wanted}, got {actual}");
                    count++;
                }
            }
        }
        finally
        {
            UnifiedEntry.ComponentRoot = previous;
            AppContext.SetData(baseKey, previousBase);
        }
        Expect(requests.Count == 0, $"{count} HubSession outcomes match the baseline without HTTP");
    }

    private static bool PlayerPresent()
    {
        foreach (var name in new[] { "rf4_x64", "join" })
        {
            var processes = System.Diagnostics.Process.GetProcessesByName(name);
            foreach (var process in processes) process.Dispose();
            if (processes.Length != 0) return true;
        }
        return false;
    }

    private static async Task<string> SessionOutcome(Task<object?> task, CancellationToken token)
    {
        object? value;
        try { value = await task; }
        catch (OperationCanceledException e) { return $"{e.GetType().Name}/token={e.CancellationToken == token}"; }
        catch (HubError e) { return $"HubError/{e.Message}"; }
        // Framework messages include localized text and per-run paths.
        catch (Exception e) { return e.GetType().Name; }
        return value switch
        {
            bool flag => flag.ToString(),
            SpaceUse => nameof(SpaceUse),
            Array { Length: 0 } => "empty array",
            null => "null",
            Task => "nested task",
            _ => JsonSerializer.SerializeToElement(value, Disk.Json) is { ValueKind: JsonValueKind.Object } json &&
                json.TryGetProperty("db", out _) && json.TryGetProperty("themeBundles", out _) ? "model" : value.GetType().Name
        };
    }
}
