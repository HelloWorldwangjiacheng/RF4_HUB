using System.Text.Json;
using Rf4Hub;
using static Scenarios;
using static System.IO.Path;

internal sealed partial class Offline
{
    private void CheckFirstPlay()
    {
        var parent = Combine(temp, "RF4");
        var child = Combine(parent, "Game");
        Put(child, "rf4_x64.exe", "stub");
        Put(child, "package.conf", "stub");
        Expect(Vault.GameFolder(parent) == child && Vault.GameFolder(child) == child,
            "one direct Game folder or the game root are accepted");
        Expect(Vault.GameCandidates([parent, child, parent, temp, "relative"]).SequenceEqual([child]),
            "local discovery requires both markers, deduplicates and never scans recursively");
        Put(parent, "rf4_x64.exe", "stub");
        Put(parent, "package.conf", "stub");
        Expect(Vault.GameCandidates([parent]).SequenceEqual([parent,child]), "ambiguous installs require user selection");
        Fails(() => Vault.GameFolder(parent), "two candidates require an explicit choice");
        CheckGameDiscoveryLimit();

        using var v = new Vault(Combine(temp, "first-play"));
        var setup = Prepare(v);
        Work local = new(internet:false);
        FirstPlayPlan Review() => v.ReviewFirstPlay(setup.BaseId, null, local);
        World Create(FirstPlayPlan plan, Work? work = null) =>
            v.PrepareFirstPlay(plan, "First solo game", false, work ?? local).GetAwaiter().GetResult();
        Fails(() => Review(), "unverified client is never chosen automatically");
        var game = v.State.Bases[0] = v.State.Bases[0] with { Channel = Standalone.Channel, Proof = Standalone.Proof };
        v.Commit();
        var plan = Review();
        Expect(plan.Server is { Kind:"installed", Local:true } && plan.Server.PackageId == setup.ServerId &&
            v.State.Worlds.Count == 0, "review prefers installed stock service and creates nothing");
        v.State.Backups.Add(new("backup", "former", "save", setup, "test", "digest", 0, 0));
        Fails(() => Create(plan), "an intervening backup blocks automatic creation");
        v.State.Backups.Clear();
        v.State.Pending.Add(new("pending", "test", setup));
        Fails(() => Review(), "unresolved jobs block first play");
        v.State.Pending.Clear();
        var external = new ScanResult("", "", "", "", "", "server", [], [], "", false, 0, 0, "source",
            new ServerInspection("test", true, true, true, false, 0));
        v.State.Externals.Add(new("outside", "source", external, "test"));
        Fails(() => Review(), "registered progress is not discarded by first play");
        v.State.Externals.Clear();
        var session = new HubSession(v, p=>p, "test", false, "");
        object? Call(string action, object args) => session.Execute(action,
            JsonSerializer.SerializeToElement(args, Disk.Json), local).GetAwaiter().GetResult();
        var issued = (FirstPlayPlan)Call("firstPlayPlan", new { id = game.Id })!;
        Fails(() => Call("firstPlay", new { token = plan.Token }), "first play requires this session’s current token");
        if (!issued.LoginReady)
            Fails(() => Call("firstPlay", new { token = issued.Token }), "missing login blocks first play before creation");
        var service = v.State.Package(setup.ServerId);
        v.State.Packages.Remove(service);
        var preview = service with { Version = "preview-20261218T103000Z-abcdef0" };
        v.State.Packages.Add(preview);
        v.State.Releases.Insert(0, v.State.Releases[0] with { Tag = preview.Version, GameVersion = game.Version });
        Expect(Review().Server?.Tag != preview.Version, "first play skips installed and catalog previews");
        v.State.Packages.Remove(preview);
        v.State.Releases.RemoveAt(0);
        var newer = v.State.Releases[0] with { Tag = "v1.0.0", GameVersion = game.Version, Sha256 = new string('a', 64) };
        v.State.Releases.Add(newer);
        Expect(Review().Server?.Tag == newer.Tag, "a newer stable download outranks the bundled catalog");
        v.State.Releases.Remove(newer);
        var missing = Review();
        Expect(missing.Server is { Local:false }, "no silent fallback to enhanced or other services");
        Fails(() => Create(missing), "no first-play download without consent");
        v.State.Packages.Add(service);
        try { Create(plan, new(token:new CancellationToken(true))); throw new Exception("Cancellation ignored"); }
        catch (OperationCanceledException) { Expect(v.State.Worlds.Count == 0, "cancelled first play creates no game"); }
        var w = Create(plan);
        Expect(w.Setup.BaseId == game.Id && !w.Setup.HasClient && !w.Setup.Mods.Any() &&
            w.FirstPlayRequest == plan.Token && Create(plan).Id == w.Id, "first play creates one stock game even on duplicate confirmation");
        v.Reload();
        for (int i = 0; i < 10; i++)
            if (Create(plan).Id != w.Id) throw new Exception("First play target changed");
        Expect(v.State.Worlds.Count == 1 && v.State.SelectedWorldId == w.Id, "retries keep the committed game after reloading");
        Fails(() => Create(issued), "a second request cannot overwrite a committed game");
        v.EditWorld(w.Id, w.Name, w.Cover, false, true);
        Fails(() => Review(), "an archived game must be recovered explicitly");
        Fails(() => Create(plan), "retries do not bypass archive protection");
    }

    private void CheckGameDiscoveryLimit()
    {
        var root = Combine(temp, "discovery");
        var first = Combine(root, "C");
        var second = Combine(root, "A");
        var last = Combine(root, "B");
        var nested = Combine(first, "rf4game", "Game");
        var firstChild = Combine(first, "Game");
        var secondChild = Combine(second, "Game");
        foreach (var folder in new[] { first, firstChild, nested, second, secondChild, last, Combine(last, "Game") })
        {
            Put(folder, "rf4_x64.exe", "stub");
            Put(folder, "package.conf", "stub");
        }
        var exeOnly = Combine(root, "exe-only");
        var configOnly = Combine(root, "config-only");
        Put(exeOnly, "rf4_x64.exe", "stub");
        Put(configOnly, "package.conf", "stub");

        IEnumerable<string> Roots()
        {
            yield return exeOnly;
            yield return first;
            yield return configOnly;
            yield return first;
            yield return second;
            yield return secondChild;
            yield return last;
            throw new InvalidOperationException("Discovery requested another root after six installations");
        }

        Expect(Vault.GameCandidates(Roots()).SequenceEqual([first, firstChild, nested, second, secondChild, last]),
            "game discovery stops at six unique valid installations in root order");
    }
}
