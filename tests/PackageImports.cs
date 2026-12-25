using System.Diagnostics;
using System.IO.Compression;
using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CSharp;
using Rf4Hub;
using static Rf4Hub.Guard;
using static Scenarios;
using static System.IO.Path;

internal sealed partial class Offline
{
    // Generate minimal assemblies without loading a plug-in or using a game installation.
    private static void FrameworkFixture(string dir)
    {
        foreach (var path in OfcmInventory.Essential.Concat(OfcmInventory.Files))
            Put(dir, path, "stub");
        Put(dir, "doorstop_config.ini", "target_assembly = BepInEx/core/BepInEx.Unity.IL2CPP.dll");
        void AssemblyFile(string name, string code)
        {
            var build = CSharpCompilation.Create(name, [CSharpSyntaxTree.ParseText(code)],
                [MetadataReference.CreateFromFile(typeof(object).Assembly.Location)],
                new CSharpCompilationOptions(OutputKind.DynamicallyLinkedLibrary));
            var result = build.Emit(Combine(dir, "BepInEx/plugins/OFCM", name + ".dll"));
            if (!result.Success) throw new Exception(string.Join("\n", result.Diagnostics));
        }
        AssemblyFile("Rf4.Ofcm.Api",
            "namespace Rf4.Ofcm.Api; public static class OfcmApi { public const string CurrentVersion = \"0.8.0\"; }");
        AssemblyFile("Rf4.Ofcm.BepInEx", "public class Entry { }");
    }

    private void CheckPackageImports()
    {
        var root = Combine(temp, "package-library");
        var framework = Combine(temp, "framework-import");
        FrameworkFixture(framework);
        var files = Disk.Files(framework).Select(f => new { path = Disk.Rel(framework, f), sha256 = Disk.Sha(f) }).ToArray();
        void Manifest(char source) => Disk.Write(Combine(framework, "ofcm-package.json"), new
        {
            schema = 1, target = "Client", platform = "win-x64", apiVersion = Vault.OfcmVersion,
            gameVersion = Vault.GameVersion, files,
            compatibility = new { schema = 1, ofcmCommit = new string(source, 40), simulatorCommit = new string('e', 40), stock = "v1.0.0" }
        });
        Manifest('a');
        var clientZip = Combine(temp, "framework-import.zip");
        ZipFile.CreateFromDirectory(framework, clientZip, CompressionLevel.Fastest, true);
        var mod = Combine(temp, "mod-import");
        var manifest = Combine(mod, "mod.json");
        Disk.Write(manifest, new { id = "example.import", version = "1", apiVersion = Vault.OfcmVersion,
            client = new { entry = "entry.txt" } });
        Put(mod, "entry.txt", "first");
        Put(mod, ".git/private", "ignored");
        var entry = new CommunityMod("example.import", "Import", "Sample", "https://github.com/example/import",
            "1", Vault.OfcmVersion, ["client"], [], "");
        var zip = Combine(temp, "server-import.zip");
        var release = ServerFixture(zip);
        CheckStagedPackages(clientZip, zip, release, entry);
        var stage = Combine(root, "staging", NewId());
        var uncommitted = NewId();
        var work = new Work(internet: false);
        string modId;
        using (var v = new Vault(root))
        {
            var client = v.ImportFramework(framework, work);
            Expect(client.Source == "local+" + new string('a', 40) && v.ImportFramework(clientZip, work).Id == client.Id,
                "same locked framework from directory and wrapped ZIP reuses one id");
            Manifest('b');
            var other = v.ImportFramework(framework, work);
            Expect(other.Source != client.Source && other.Id != client.Id && other.Digest == client.Digest,
                "identical framework payloads retain distinct source commits");
            Put(framework, "winhttp.dll", "edit");
            Fails(() => v.ImportFramework(framework, work), "framework reimport still verifies inventory hashes");

            v.State.Releases.Add(release);
            var server = v.ImportServer(zip, work, release, release.Sha256);
            Fails(() => v.ImportServer(zip, work, release with { Tag = "v9.9.9" }), "server reuse checks the reviewed release");
            Fails(() => v.ImportServer(zip, work, release, new string('0', 64)), "server reuse checks the reviewed archive hash");
            var addon = v.ImportMod(manifest, work, entry);
            modId = addon.Id;
            var index = v.Index("packages", addon.Id);
            Expect(addon.Source == entry.Repo && index.Count == 2 && Disk.Digest(index) == addon.Digest &&
                index.Sum(x => x.Bytes) == addon.Bytes && index.All(x => Disk.Sha(Disk.Child(v.PackagePath(addon.Id), x.Path)) == x.Sha256),
                "registered mod index matches payload bytes and excludes .git");
            var stateFile = Combine(root, "library.json");
            var committed = Disk.Sha(stateFile);
            var old = v.State;
            v.Reload();
            old.Packages.Clear();
            Expect(v.ImportMod(mod, work).Id == addon.Id && v.ImportServer(zip, work).Id == server.Id &&
                v.ImportFramework(clientZip, work).Id == client.Id && Disk.Sha(stateFile) == committed,
                "after reload all three imports reuse current entries without another commit");
            var prior = v.State;
            prior.Releases.Clear();
            var reload = new Work(_ => { if (ReferenceEquals(v.State, prior)) v.Reload(); }, internet: false);
            Expect(v.ImportServer(zip, reload, release).Id == server.Id && !ReferenceEquals(v.State, prior),
                "server matching reads the current release list after archive verification");
            Fails(() => v.ImportMod(mod, work, entry with { Version = "2" }), "validate expected mod version before reuse");
            Fails(() => v.ImportMod(mod, work, entry with { Sides = ["server"] }), "validate expected mod sides before reuse");
            Put(mod, "entry.txt", "other");
            using var cancel = new CancellationTokenSource();
            try
            {
                v.ImportMod(mod, new Work(p => { if (p.Done == p.Total) cancel.Cancel(); }, cancel.Token));
                throw new Exception("cancelled package was published");
            }
            catch (OperationCanceledException) when (cancel.IsCancellationRequested) { }
            Expect(v.State.Packages.Count == 4 && v.State.Events.Count(e => e.Task == "添加组件") == 4 &&
                Disk.Sha(stateFile) == committed && Directory.GetDirectories(Combine(root, "packages")).Length == 4 &&
                !Directory.EnumerateFileSystemEntries(Combine(root, "staging")).Any(),
                "failed imports and cancellation after the last copy leave no package, event or stage");
            Put(stage, "record/files/incomplete", "interrupted");
            var record = Combine(root, "staging", NewId(), "record");
            var file = Put(Combine(record, "files"), "entry.txt", "uncommitted");
            Disk.Write(Combine(record, "index.json"), new[] { file });
            Directory.Move(record, v.Location("packages", uncommitted));
        }
        using var reopened = new Vault(root, existingOnly: true);
        Expect(!Directory.Exists(stage) && reopened.State.Packages.Count == 4 &&
            File.ReadAllText(Combine(reopened.PackagePath(modId), "entry.txt")) == "first",
            "restart removes abandoned staging and preserves registered content");
        Expect(!reopened.State.Packages.Any(p => p.Id == uncommitted) &&
            File.ReadAllText(Combine(reopened.PackagePath(uncommitted), "entry.txt")) == "uncommitted",
            "restart preserves a renamed package without registering it after an interrupted commit");
        var changed = reopened.ImportMod(mod, work);
        Expect(changed.Id != modId && changed.Digest != reopened.State.Package(modId).Digest,
            "retry with changed mod content registers a separate package");
        CheckStageCleanup();
    }

    private void CheckStageCleanup()
    {
        var root = Combine(temp, "cleanup-library");
        var old = Combine(root, "staging", NewId(), "old");
        using var output = new StringWriter();
        using var listener = new TextWriterTraceListener(output);
        string path;
        FileStream? locked = null;
        Trace.Listeners.Add(listener);
        try
        {
            using (var vault = new Vault(root))
            {
                Put(old, "entry.txt", "rollback");
                using var stage = new Vault.Stage(vault);
                path = stage.Path;
                locked = File.Create(Combine(path, "private-entry.txt"));
            }
            using var retry = new Vault(root, existingOnly: true);
            Expect(Directory.Exists(path) && output.ToString() ==
                $"Stage cleanup failed during Dispose (IOException){Environment.NewLine}" +
                $"Stage cleanup failed during Recover (IOException){Environment.NewLine}",
                "stage cleanup reports failure without exposing paths");
        }
        finally
        {
            Trace.Listeners.Remove(listener);
            locked?.Dispose();
        }
        using var reopened = new Vault(root, existingOnly: true);
        Expect(!Directory.Exists(path) && File.ReadAllText(Combine(old, "entry.txt")) == "rollback",
            "restart retries unlocked staging and keeps rollback data without a journal");
    }

    private void CheckStagedPackages(string clientZip, string serverZip, ServerRelease release, CommunityMod entry)
    {
        var work = new Work(internet: false);
        var staging = Combine(temp, "standalone-imports");
        var client = new FrameworkImport(_ => throw new Exception("local import queried revisions"), "");
        var framework = client.Prepare(clientZip, Combine(staging, "client"), work, "local", null, null);
        var installed = framework.Describe("client", "date");
        Expect(installed.Source == "local+" + new string('a', 40) && installed.Version == Vault.OfcmVersion &&
            installed.Digest == Disk.Digest(framework.Files) && framework.FindExisting([
                installed with { Source = "local" }, installed with { ClientArchive = release.Sha256 }, installed]) == installed,
            "framework reuse requires matching source and archive as well as verified payload");

        using var archive = File.OpenRead(serverZip);
        var standalone = ServerImport.Inspect(archive, () => [release], null, release, release.Sha256, work);
        var server = standalone.Prepare(Combine(staging, "server"), work,
            new OfflineResources("", (_, _, _) => throw new Exception("standalone generated an identity")));
        var stock = server.Describe("server", "date");
        Expect(standalone.FindInitialized([stock]) == null && server.FindExisting([stock]) == stock &&
            stock.Source == "OpenFisherCommunity" && stock.Version == release.Tag,
            "standalone servers require staged payload verification before reuse");
        var pin = new OfflineResource(release.Tag, release.Sha256, release.Name, release.Bytes, release.Sha256);
        var offline = ServerImport.Inspect(archive, () => [release], pin, release, release.Sha256, work);
        var local = stock with { Source = "offline" };
        var core = ServerImport.Inspect(archive, () => [release with { CoreCommit = new string('c', 40) }], null, null, null, work);
        var initialized = stock with { Source = "core:" + release.Sha256 };
        Expect(offline.FindInitialized([stock, initialized, local with { GameVersion = "old" }, local]) == local &&
            core.FindInitialized([local, initialized with { Version = "old" }, initialized]) == initialized,
            "pinned offline resources take precedence and reuse only their own matching local identity");
        Fails(() => ServerImport.Inspect(archive, () => [release], pin, release, new string('0', 64), work),
            "a pinned offline resource cannot bypass the reviewed digest");

        var bundle = Combine(temp, "mod-bundle-import");
        var folder = Combine(bundle, "Mods", "OFCM", entry.Id);
        Disk.Write(Combine(folder, "mod.json"), new { id = entry.Id, version = entry.Version,
            apiVersion = entry.ApiVersion, client = new { entry = "entry.txt" } });
        Put(folder, "entry.txt", "fixture");
        Put(bundle, "Tools/Sample/tool.txt", "companion");
        var bundled = Combine(temp, "mod-bundle-import.zip");
        ZipFile.CreateFromDirectory(bundle, bundled);
        var addon = ModImport.Prepare(bundled, Combine(staging, "mod"), work, entry);
        var preview = addon.Describe("preview", "");
        Expect(preview.Mod?.ClientBundle == true && addon.Files.Count == 3 && preview.Source == entry.Repo &&
            addon.FindExisting([preview with { Kind = "server" }, preview with { Source = "local" }])?.Source == "local",
            "MOD bundle includes its companion and reuses equal payloads across origins within its kind");
        Put(bundle, "Tools/OFCM/foreign.txt", "blocked");
        Fails(() => ModImport.Prepare(bundle, Combine(staging, "invalid"), work, entry),
            "an untrusted bundle cannot overwrite OFCM tools");
        Expect(!Directory.EnumerateFiles(staging, "index.json", SearchOption.AllDirectories).Any(),
            "standalone importers leave index publication to the library");
    }
}
