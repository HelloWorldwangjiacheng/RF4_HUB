using System.IO.Compression;
using System.Text.Json;
using Rf4Hub;
using static Scenarios;
using static System.IO.Path;

internal sealed partial class Offline
{
    private sealed class NoRequests : HttpMessageHandler
    {
        public int Count { get; private set; }
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancellationToken)
        {
            Count++;
            throw new InvalidOperationException("Local preview contacted a remote feed");
        }
    }

    private ServerRelease ServerFixture(string file)
    {
        Directory.CreateDirectory(GetDirectoryName(file)!);
        using (var zip = ZipFile.Open(file, ZipArchiveMode.Create))
            foreach (var name in new[]{"bin/launcher.exe","bin/seed.exe","bin/gateway.exe","bin/gameserver.exe",
                "bin/admin.exe","bin/join.json","server_data/static.sqlite3","config.yaml"})
            {
                using var writer = new StreamWriter(zip.CreateEntry("bundle/" + name).Open());
                writer.Write(name == "bin/join.json" ? "{}" : name == "config.yaml" ? "launcher: {}" : "fixture");
            }
        return new("v8.9.10", "4.0.25034", GetFileName(file), new FileInfo(file).Length, Disk.Sha(file));
    }

    private void CheckDownloadSize()
    {
        using var vault = new Vault(Combine(temp, "download-size"));
        var downloads = Combine(vault.Root, "downloads");
        var zip = Combine(downloads, "package.zip");
        var part = Combine(downloads, "pending.part");
        var note = Combine(downloads, "notes.txt");
        var other = Combine(downloads, "other.ZIP");
        File.WriteAllBytes(zip, [1, 2, 3]);
        File.WriteAllBytes(part, [4, 5]);
        File.WriteAllText(note, "keep");
        File.WriteAllText(other, "keep too");

        var size = vault.DownloadSize();
        vault.ClearDownloads();
        Expect(size == 5 && vault.DownloadSize() == 0 && !File.Exists(zip) && !File.Exists(part) &&
            File.ReadAllText(note) == "keep" && File.ReadAllText(other) == "keep too",
            "download size counts only removable packages and keeps unrelated files");
    }

    private void CheckLocalResources()
    {
        CheckDownloadSize();
        using var requests = new NoRequests();
        using var http = new HttpClient(requests);
        var bundle = Combine(temp, "bundle", "components");
        using var v = new Vault(Combine(temp,"local-resources")) { BundleFolder = bundle, ModFeed = http, RevisionFeed = http, ServerFeed = http };
        var basic = Prepare(v) with { FrameworkId = "" };
        var file = Combine(temp, "trusted-source", "stock.zip");
        var release = ServerFixture(file);
        v.State.Releases.Add(release);
        var setup = basic with { ServerId = Vault.StockIntent + release.Tag };
        ChangeSet Preview(Setup request) => v.PreviewInstall(request, null, null, new()).GetAwaiter().GetResult();
        Setup Apply(ChangeSet plan) => v.Provision(plan, null, new(internet:false)).GetAwaiter().GetResult();
        var initial = Preview(setup);
        Expect(initial.RequiresNetwork && initial.Steps!.Single().Bytes == release.Bytes, "catalog metadata alone needs a download");
        Fails(() => Apply(initial), "no network authorization means no provisioning");
        var session = new HubSession(v, p=>p, "test", false, "");
        object? Call(string action, object args) => session.Execute(action, JsonSerializer.SerializeToElement(args,Disk.Json),
            new()).GetAwaiter().GetResult();
        v.Preferences(v.State.Preferences with { LocalResourcesOnly = false, CheckUpdates = false, InstallUpdates = true });
        Expect(v.State.Preferences is { CheckUpdates:true, InstallUpdates:true },
            "auto-update keeps the legacy check flag in sync");
        v.Preferences(v.State.Preferences with { LocalResourcesOnly = false, CheckUpdates = true, InstallUpdates = false });
        Expect(v.State.Preferences is { CheckUpdates:false, InstallUpdates:false },
            "automatic detection no longer depends on the legacy check flag");
        v.Preferences(v.State.Preferences with { LocalResourcesOnly = true, CheckUpdates = true, InstallUpdates = true });
        v.Reload();
        Expect(v.State.Preferences is { LocalResourcesOnly:true, CheckUpdates:false, InstallUpdates:false },
            "local-only persists and clears automatic updates");
        foreach (var action in new[]{"refresh","community","revisions"})
            Fails(() => Call(action, new { preview=true, page=1 }), "local-only blocks " + action);
        Call("plan", new { setup });
        Fails(() => Call("create", new { setup, name="blocked", cover=0, network=true }),
            "network consent cannot override the local-only preference");
        Expect(requests.Count == 0 && v.State.Worlds.Count == 0, "blocked actions never reach HTTP or create a world");
        v.Preferences(v.State.Preferences with { LocalResourcesOnly = false });
        Call("plan", new { setup });
        Fails(() => Call("create", new { setup, name="never", cover=0 }), "bridge requires consent before downloading");
        Expect(v.State.Worlds.Count == 0, "missing materials cannot create a world");
        var cache = Combine(v.Root, "downloads", release.Sha256 + ".zip");
        var part = ChangeExtension(cache, "part");
        File.WriteAllBytes(part, File.ReadAllBytes(file)[..31]);
        Expect(Preview(setup).Steps!.Single().Stock is { Kind:"partial", Received:31 }, "partial download is not ready");
        var beside = Combine(bundle, release.Name);
        Directory.CreateDirectory(bundle);
        File.Copy(file, beside);
        Expect(v.CheckServer(release).Kind == "candidate" && Preview(setup).Steps!.Single().Stock?.Kind == "bundled",
            "bundled ZIP is verified before it is advertised as ready");
        var local = Combine(v.Root, "components", release.Name);
        Directory.CreateDirectory(GetDirectoryName(local)!);
        File.Copy(file, local);
        Expect(Preview(setup).Steps!.Single().Stock?.Kind == "library", "library components precede bundled materials");
        File.Copy(file,cache);
        var plan = Preview(setup);
        Expect(plan.Steps!.Single() is { Bytes:0, Stock.Kind:"cache" } && !plan.RequiresNetwork &&
            plan.Blocks.Count == 0, "verified download cache takes precedence and needs zero bytes");
        var damaged = File.ReadAllBytes(file);
        damaged[^1] ^= 1;
        File.WriteAllBytes(cache, damaged);
        Fails(() => Apply(plan), "changing the reviewed archive never switches sources or downloads");
        Expect(Preview(setup).Steps!.Single().Stock?.Kind == "library", "a fresh preview can find a different valid local copy");
        File.Delete(local);
        File.Delete(beside);
        Expect(Preview(setup).Blocks.Count > 0 && !Preview(setup).RequiresNetwork, "corrupt cache does not silently download");
        File.Copy(file, cache, true);
        var loaded = Apply(Preview(setup));
        Expect(v.State.Package(loaded.ServerId).Version == release.Tag && Apply(Preview(setup)).ServerId == loaded.ServerId,
            "verified cache installs offline and resolves to the same installed ID on retry");
        v.State.Community.Add(new("sample.unavailable","Example","Author","https://github.com/example/mod",
            "1.0","0.8.0",["client"],[],""));
        var missing = Preview(basic with { Mods=[new(Vault.ModIntent+"sample.unavailable")] });
        Expect(missing.MissingMod=="sample.unavailable" && missing.Blocks.Count>0, "missing manifest asks for a package");
        var parent = Mod(v, "demo.needsremote", ["sample.unavailable"]);
        var transitive = Preview(basic with { Mods=[new(parent.Id)] });
        Expect(transitive.MissingMod=="sample.unavailable", "transitive dependencies need their own consent");
        var build = Preview(basic with { ServerId=Vault.ServerIntent, ServerRevision="latest" });
        Expect(build.RequiresNetwork && build.Steps!.Any(s=>s.BuildOnline) && requests.Count==0,
            "floating OFCM and MOD preview use no network and show online builds explicitly");
    }
}
