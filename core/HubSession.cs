namespace Rf4Hub;

// All previews and scan handles belong to one library session. The host supplies
// the system picker capability, never a generic filesystem command.
public sealed partial class HubSession(Vault vault, Func<string, string> Chosen, string? version, bool portable, string beside,
    Action<string, ExtraBackupPlan, Work>? elevateBackup = null)
{
    public object Model(bool withThemes = true)
    {
        var db = vault.State;
        var current = vault.Runtime();
        var saveIds = db.Worlds.Where(x => vault.HasSave(x.Id)).Select(x => x.Id).ToArray();
        var builds = new List<object>();
        var compatibleBuilds = new List<string>();
        foreach (var r in vault.Builds())
        {
            var server = vault.Built("enhanced", r);
            if (server?.Id is string id) compatibleBuilds.Add(id);
            builds.Add(new
            {
                r.Commit, r.Date, r.Title, r.Stock, r.Simulator, r.Api, r.Game, r.Go, r.ServerVersion, r.Release, r.Compatibility, r.Host,
                resourceTags = vault.ResourceTags(r).ToArray(),
                clientReady = vault.Built("framework", r) != null, serverReady = server != null,
                clientAvailable = vault.CanPrepare(r, true), serverAvailable = vault.CanPrepare(r, false)
            });
        }
        return new
        {
            db,
            systemLanguage = System.Globalization.CultureInfo.CurrentUICulture.TwoLetterISOLanguageName,
            root = vault.Root,
            bundledMods = vault.BundledMods(),
            localClient = vault.HasLocalClient(),
            portable,
            beside,
            reserve = Disk.ReserveBytes,
            ofcm = new
            {
                api = Vault.Fallback.Api, supportedApis = new[] { Vault.OfcmVersion, Vault.WaterApi }, stock = Vault.EnhancedSourceVersion, buildSpace = Vault.BuildSpace,
                simulatorPin = Vault.SimulatorPin, frameworkPin = Vault.FrameworkPin,
                needsCatalog = vault.NeedsCatalog,
                builds,
                compatibleBuilds
            },
            available = new DriveInfo(Path.GetPathRoot(vault.Root)!).AvailableFreeSpace,
            current,
            entry = new
            {
                name = "RF4 Hub",
                managesServices = true,
                managesLogin = true,
                loginReady = UnifiedEntry.LoginReady(),
                canStartFresh = vault.CanStartFresh,
                onlineModes = new[] { "local", "lan" },
                compatibility = "RF4 Hub Compatibility",
            },
            controls = EnvironmentActions.For(db, current),
            appearance = Appearance.Current,
            themeBundles = withThemes ? ThemeBundle.BuiltIn.Value : null,
            saveIds,
            modDrift = db.Worlds.Where(vault.HasModDrift).Select(w => w.Id).ToArray(),
            diagnostics = db.Worlds.ToDictionary(w => w.Id, w => vault.Diagnostics(w.Id)),
            downloadSize = vault.DownloadSize(),
            serverSources = db.Releases.Select(r => vault.CheckServer(r)).ToArray(),
            partials = db.Releases.Select(r => new { r.Tag, r.Bytes, received = vault.PartialSize(r) }).Where(x => x.received > 0).ToArray(),
            version
        };
    }

    public async Task<object?> Execute(string action, JsonElement a, Work work)
    {
        if (vault.State.Preferences.LocalResourcesOnly) work = work.RestrictResources();
        var args = new RequestArguments(a);
        var id = args.Text("id");

        // Only an unmatched group returns null. A matched operation can yield a null result.
        var result = TryLibraryCommand(action, id, args, work)
            ?? TryScanCommand(action, id, args, work)
            ?? TryComponentCommand(action, id, args, work)
            ?? TryInstallCommand(action, id, args, work)
            ?? TryWorldCommand(action, id, args, work)
            ?? TrySaveCommand(action, id, args, work)
            ?? TryConnectionCommand(action, id, args, work)
            ?? throw new HubError("此操作不受支持。");
        return await result;
    }

    private static ValueTask<object?> Reply(object? value) => new(value);
    private static async ValueTask<object?> ReplyAsync<T>(Task<T> task) => await task;

    private string? OptionalPath(RequestArguments args, string key) =>
        args.Text(key) is { Length: > 0 } path ? Chosen(path) : null;
}
