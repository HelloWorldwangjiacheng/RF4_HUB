using System.IO.Compression;
using System.Text;
using System.Text.Json;
using Rf4Hub;
using static Scenarios;
using static System.IO.Path;
using static Rf4Hub.Guard;

internal sealed partial class Offline
{
    private void CheckPrebuilt()
    {
        using var feed = new ServerListing();
        using var http = new HttpClient(feed);
        using var v = new Vault(Combine(temp, "negotiated")) { RevisionFeed=http };
        var local = new Work(internet:false);
        const string game = "4.0.25034", tag = "preview-20261218T103000Z-aaaaaaa";
        var simulator = new string('b',40);
        var commit = new string('c',40);
        var setup = Prepare(v);
        var stock = Add(v, "server", ("bin/launcher.exe","launcher"),("config.yaml","launcher: {}\n"),
            (ServerResources.Database, "fixture"), (ServerResources.Catalog, "{}"));
        string Hash(string text) => Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(Encoding.UTF8.GetBytes(text)));
        var resources = new ServerResources(Hash("fixture"), Hash("{}"));
        var host = new HostContract("1",game,new string('a',40),["request-hooks","another-hook"],resources);
        var installed = stock with { Version=tag, Host=host, Source="core:"+new string('d',64) };
        v.State.Packages[v.State.Packages.IndexOf(stock)] = installed;
        var files = Vault.BinaryFiles.ToDictionary(x=>x, Hash);
        var manifest = Combine(temp, "published.json");
        string Manifest(string api = Vault.WaterApi) => JsonSerializer.Serialize(new {
            schema=1,component="ofcm",gameVersion=game,apiVersion=api,platform="win-x64",commit,
            stock="v0.1.13",goVersion="1.28.0", requires=new { rf4ssHostApi=">=1 <2", gameVersion=game },
            capabilities=new[] { "request-hooks" }, files, upstream=new {
                schema=1,component="rf4ss",gameVersion=game,hostApi="1",commit=simulator,
                version="v0.1.13+bbbbbbb",capabilities=new[]{"request-hooks","future"},
                resources=new Dictionary<string,string> {
                    [ServerResources.Database]=resources.Static, [ServerResources.Catalog]=resources.Parts } }
        });
        File.WriteAllText(manifest, Manifest());
        feed.Files[14] = manifest;
        var zip = Combine(temp, "binary.zip");
        void Pack(string? extra=null, string? changed=null)
        {
            using var stream = File.Create(zip);
            using var archive = new ZipArchive(stream,ZipArchiveMode.Create);
            void Write(string path,string text)
            {
                using var writer = new StreamWriter(archive.CreateEntry(path).Open());
                writer.Write(text);
            }
            foreach (var name in Vault.BinaryFiles) Write(name, name == changed ? "modified" : name);
            Write(OfcmRelease.Contract, Manifest() + (changed == OfcmRelease.Contract ? " " : ""));
            if (extra != null) Write(extra, "extra");
        }
        Pack();
        string Listing(bool partial=false, bool interop=false)
        {
            object Asset(string name, long id, string path) => new {
                name, id, size=new FileInfo(path).Length, state="uploaded", digest="sha256:"+Disk.Sha(path) };
            List<object> assets = [Asset(OfcmRelease.Player,11,zip), Asset(OfcmRelease.Patch,12,zip),
                Asset(OfcmRelease.ServerBinary,13,zip)];
            if (!partial) assets.Add(Asset(OfcmRelease.Contract,14,manifest));
            if (interop) assets.Add(new { name=OfcmRelease.InteropName, id=15, size=555, state="uploaded",
                digest="sha256:"+Hash("interop") });
            return JsonSerializer.Serialize(new[] { new {tag_name="preview-"+commit[..12],draft=false,prerelease=true,
                target_commitish=commit,published_at="2026-12-19T13:00:00Z",assets } });
        }
        int Discover() => v.Discover(new()).GetAwaiter().GetResult();
        File.WriteAllText(manifest,Manifest("2.0.0"));
        feed.Json=Listing();
        Expect(Discover()==0,"unknown OFCM API does not hide other usable releases or become a source build");
        File.WriteAllText(manifest,Manifest());
        feed.Json=Listing();
        Expect(Discover()==1,"find published binaries from asset metadata only");
        var r = v.Builds().Single(x=>x.Commit==commit);
        Expect(r.Simulator==simulator && r.Host!.Commit!=host.Commit && v.ResourceTags(r).Contains(tag),
            "use the compiled upstream identity with compatible resources from another commit");
        using (var localAssetVault = new Vault(Combine(temp, "local-ofcm-asset")))
        {
            localAssetVault.State.Revisions.Add(r);
            var localAsset = localAssetVault.ImportOfcmAsset(zip, new());
            Expect(localAsset.Tag == r.Release!.Tag && localAsset.Kind == "客户端" &&
                File.Exists(Combine(localAssetVault.Root, "downloads", r.Release.Client.Sha256 + ".zip")),
                "local OFCM release ZIP is matched and cached for the selected revision");
            var promoted = r with { Release = r.Release! with { Tag = "v9.9.9", Preview = false,
                Client = new OfcmFile(21, 7, Hash("promoted-client")),
                Overlay = new OfcmFile(22, 8, Hash("promoted-overlay")),
                Server = new OfcmFile(23, 9, Hash("promoted-server")) } };
            localAssetVault.State.Revisions.Add(promoted);
            Expect(localAssetVault.Builds().Single(x => x.Commit == r.Commit).Release!.Tag == "v9.9.9" &&
                localAssetVault.ImportOfcmAsset(zip, new()).Tag == r.Release.Tag,
                "local OFCM import also checks releases hidden by same-commit promotion");
            Fails(() => localAssetVault.ImportOfcmAsset(manifest, new()),
                "unmatched OFCM component ZIP is rejected");
        }
        var old = r with { Compatibility=null, Host=null };
        v.State.Revisions.Remove(r);
        v.State.Revisions.Add(old);
        Expect(Discover()==1 && v.Builds().Single(x=>x.Commit==commit).Host==r.Host,
            "recover an old Hub catalog without keeping its stale upstream lock");
        feed.Json=Listing(partial:true);
        Fails(()=>Discover(),"a partial release cannot silently select a source build");
        feed.Json=Listing().Replace(Disk.Sha(zip),new string('f',64));
        Fails(()=>Discover(),"a known release cannot replace the binary after discovery");
        Expect(v.Builds().Single(x=>x.Commit==commit)==r,"failed refresh preserves the cached release");
        var draft = setup with { FrameworkId="", ServerId=Vault.ServerIntent, ServerRevision="latest", StockTag=tag };
        var legacyClient = setup with { FrameworkId = Vault.ClientIntent, ClientRevision = r.Commit };
        var missing = v.PreviewInstall(legacyClient, null, null, local).GetAwaiter().GetResult();
        Expect(missing.Blocks.Count > 0 && missing.Steps!.Single().Action == "缺少本地组件" && !missing.RequiresNetwork,
            "legacy client without local components offers a picker, with no speculative download");
        feed.Json = Listing(interop:true);
        Expect(Discover() == 1, "existing catalog may learn the first published interop digest");
        var autoInterop = v.Builds().Single(x => x.Commit == commit);
        feed.Json = Listing();
        Fails(() => Discover(), "a published interop cannot disappear from its tag");
        feed.Json = Listing(interop:true).Replace(Hash("interop"),Hash("replacement"));
        Fails(() => Discover(), "a published interop cannot be replaced at the same tag");
        Expect(v.Builds().Single(x => x.Commit == commit) == autoInterop, "failed checks preserve the reviewed interop");
        var autoClient = setup with { FrameworkId = Vault.ClientIntent, ClientRevision = autoInterop.Commit };
        var autoPlan = v.PreviewInstall(autoClient, null, null, local).GetAwaiter().GetResult();
        Expect(autoPlan.Blocks.Count == 0 && autoPlan.Steps!.Single(x => x.Key == Vault.ClientIntent).Bytes ==
            autoInterop.Release!.Client.Bytes + autoInterop.Release.Interop!.Bytes &&
            autoPlan.Steps!.Single(x => x.Key == Vault.ClientIntent).Action == "安装发布包",
            "published interop lets a clean client preview without a local component");
        Fails(() => v.Provision(autoPlan, null, local).GetAwaiter().GetResult(), "client download needs explicit confirmation");
        var brokenChoice = v.PreviewInstall(autoClient, null, Combine(temp,"gone.zip"), local).GetAwaiter().GetResult();
        Expect(brokenChoice.Blocks.Count > 0 && !brokenChoice.RequiresNetwork,
            "missing manual selection never silently switches to a download");
        var clientCache = Combine(v.Root, "downloads", autoInterop.Release!.Client.Sha256+".zip");
        File.Copy(zip,clientCache);
        var oneFile = v.PreviewInstall(autoClient, null, null, local).GetAwaiter().GetResult();
        Expect(oneFile.Steps!.Single().Client is { PlayerBytes:0, InteropBytes:555, PublishedInterop:true } &&
            !v.CanPrepare(autoInterop with { Release=autoInterop.Release with { Archived=true } }, true),
            "cached client alone does not make a withdrawn distribution usable");
        File.Delete(clientCache);
        var session = new HubSession(v, path => path, "test", false, "");
        var args = JsonSerializer.SerializeToElement(new { revision=autoInterop.Commit, network=true });
        Fails(() => session.Execute("buildClient", args, new()).GetAwaiter().GetResult(),
            "release manager rejects a direct install without reviewing the selection");
        session.Execute("reviewClient", args, local).GetAwaiter().GetResult();
        var prefs = v.State.Preferences;
        v.State.Preferences = prefs with { LocalResourcesOnly=true };
        Fails(() => session.Execute("buildClient", args, new()).GetAwaiter().GetResult(),
            "release manager honors local-only settings despite a network flag");
        v.State.Preferences = prefs;
        var cancelled = new CancellationToken(true);
        var retry = session.Execute("buildClient", args, new(token: cancelled));
        try { retry.GetAwaiter().GetResult(); throw new Exception("Expected cancellation"); }
        catch (OperationCanceledException e)
        {
            Expect(e.CancellationToken == cancelled && retry.IsCanceled,
                "failed client install preserves the review and retries with the new cancellation token");
        }
        var actual = Environment.GetEnvironmentVariable("RF4HUB_INTEROP_ZIP");
        if (!string.IsNullOrEmpty(actual) && File.Exists(actual))
        {
            var component = new OfcmFile(15, new FileInfo(actual).Length, Disk.Sha(actual));
            var real = autoInterop with { Release=autoInterop.Release with { Interop=component } };
            v.State.Revisions[v.State.Revisions.IndexOf(autoInterop)] = real;
            var manual = v.ReviewClient(commit, actual, local);
            Expect(manual is { Client.PublishedInterop:false, Client.InteropBytes:0 } &&
                manual.Source == actual && manual.Bytes == real.Release!.Client.Bytes,
                "a manual ZIP takes precedence and costs no interop download");
            var dir = Combine(v.Root, "components");
            Directory.CreateDirectory(dir);
            foreach (var name in new[] { OfcmRelease.InteropName, "interop-" + game + ".zip" })
            {
                var file = Combine(dir, name);
                File.Copy(actual, file);
                var picked = v.ReviewClient(commit, null, local);
                Expect(picked.Source == file && picked.Bytes == manual.Bytes, "discover a verified offline component as " + name);
                File.Delete(file);
                Fails(() => v.InstallClient(picked, new()).GetAwaiter().GetResult(),
                    "a vanished offline package cannot silently turn into another download");
            }
            var runtime = InteropBundle.Extract(actual, Combine(temp, "real-source"), local, game, true);
            Expect(v.ReviewClient(commit, runtime, local).Bytes == manual.Bytes,
                "a complete local directory only charges for the player archive");
            var sparse = Combine(dir,"interop-"+game);
            Directory.CreateDirectory(sparse);
            foreach (var name in OfcmInventory.WaterInterop)
                File.Copy(Combine(runtime, name+".dll"), Combine(sparse, name+".dll"));
            var fallback = v.ReviewClient(commit, null, local);
            Expect(fallback.Client?.PublishedInterop == true && fallback.Bytes == manual.Bytes + component.Bytes,
                "an old partial folder cannot hide the automatic download");
            Fails(() => v.ReviewClient(commit, sparse, local), "never override a manually selected incomplete directory");
            var cache = Combine(v.Root,"downloads",component.Sha256+".zip");
            File.Copy(actual, cache);
            var cached = v.ReviewClient(commit, null, local);
            Expect(cached.Client is { PublishedInterop:true, InteropBytes:0 } && cached.Bytes == manual.Bytes,
                "reuse an independently verified interop cache");
            using (var stream = File.OpenWrite(cache)) stream.WriteByte(0);
            Fails(() => v.InstallClient(cached, new()).GetAwaiter().GetResult(),
                "a player-only download cannot grant permission to replace a damaged interop cache");
            File.Copy(actual, cache, true);
            File.Copy(zip, clientCache);
            var offline = v.ReviewClient(commit, null, local);
            Expect(offline.Bytes == 0, "both client downloads can be reused offline");
            File.Delete(clientCache);
            Fails(() => v.InstallClient(offline, new()).GetAwaiter().GetResult(),
                "a missing player archive never expands the approved download");
            v.State.Revisions[v.State.Revisions.IndexOf(real)] = autoInterop;
        }
        v.State.Revisions[v.State.Revisions.IndexOf(autoInterop)] = r;
        ChangeSet Plan() => v.PreviewInstall(draft,null,null,local).GetAwaiter().GetResult();
        void Apply(ChangeSet plan) => v.Provision(plan,null,local).GetAwaiter().GetResult();
        string Cache() => Combine(v.Root, "downloads", Disk.Sha(zip)+".zip");
        Expect(Plan().RequiresNetwork && Plan().Steps!.All(x=>x.Key!="tool" && !x.BuildOnline),
            "first plan charges only for the binary and never requests compilers");
        var initial = v.State.Packages.Count;
        File.Copy(zip, Cache(),true);
        var plan = Plan();
        Expect(plan.Blocks.Count==0 && !plan.RequiresNetwork && plan.Steps!.Last().Revision==r,
            "preview locks an offline precompiled pair");
        var badResources = installed with { Host=host with { Resources=resources with { Parts=Hash("different") } } };
        v.State.Packages[v.State.Packages.IndexOf(installed)] = badResources;
        Fails(()=>Apply(plan),"resource choice rechecked after preview");
        v.State.Packages[v.State.Packages.IndexOf(badResources)] = installed;
        using (var stream=File.OpenWrite(Cache())) stream.WriteByte(0);
        Fails(()=>Apply(plan),"damaged binary cache cannot turn an offline preview into a download");
        File.Copy(zip, Cache(),true);
        string originalZip = Cache();
        foreach (var (unexpected, changed) in new[] { ("other.exe",""), ("",OfcmRelease.Contract), ("","bin/seed.exe") })
        {
            Pack(unexpected=="" ? null : unexpected,changed);
            File.Copy(zip,Cache(),true);
            var altered = r with { Release=r.Release! with { Server=new(13,new FileInfo(zip).Length,Disk.Sha(zip)) } };
            v.State.Revisions[v.State.Revisions.IndexOf(r)] = altered;
            Fails(()=>Apply(plan),"changed revision invalidates the confirmation");
            Fails(()=>Apply(Plan()),"reject extra entries, inner manifest drift and modified files");
            v.State.Revisions[v.State.Revisions.IndexOf(altered)] = r;
        }
        Expect(v.State.Packages.Count==initial && File.Exists(originalZip),"invalid bundles install nothing and preserve the good cache");
        Apply(plan);
        v.Reload();
        var ready = v.Built("enhanced",r,tag);
        Expect(ready?.Pair?.ResourceDigest==installed.Digest && ready.Host==r.Host && !Plan().RequiresNetwork &&
            Plan().Steps!.Single().PackageId==ready.Id, "verified binaries survive reload without rebuilding");
        File.Copy(originalZip, zip, true);
        var original = v.State.Revisions.Single(x=>x.Commit==commit);
        var stable = original with { Release=original.Release! with { Tag="v0.9.0", Preview=false,
            Server=original.Release.Server! with { Id=113 } } };
        var previewRow = JsonSerializer.Deserialize<JsonElement>(Listing())[0].GetRawText();
        string stableRow = previewRow.Replace(original.Release!.Tag,stable.Release!.Tag)
            .Replace("\"prerelease\":true","\"prerelease\":false")
            .Replace("\"id\":13,","\"id\":113,");
        feed.Json = "[" + previewRow + "," + stableRow + "]";
        Expect(Discover()==2 && v.Builds().Single(x=>x.Commit==commit).Release==stable.Release &&
            v.State.Revisions.Count(x=>x.Commit==commit)==2,"stable promotion can share the OFCM commit without erasing preview receipts");
        feed.Json = "[" + stableRow.Replace("\"id\":113,","\"id\":114,") + "]";
        Fails(()=>Discover(),"same-tag artifact replacement remains forbidden after promotion");
        var legacy = new OfcmInventory.Compatibility(1,commit,simulator,r.Stock);
        Fails(()=>legacy.Validate(r,game,r.Api),"a legacy client cannot bypass the new range check");
        var client = legacy with { SimulatorCommit=host.Commit, OfcmApi=r.Api, Rf4ssHostApi=">=1 <2", Capabilities=["request-hooks"] };
        client.Validate(r,game,r.Api);
        Fails(()=>(client with { Capabilities=["different"] }).Validate(r,game,r.Api),"client and server must publish the same requirements");

        JsonElement Model() => JsonSerializer.SerializeToElement(session.Model(false), Disk.Json).GetProperty("ofcm");
        var before = Model();
        var fallbackPackage = ready! with { Id = NewId(), Source = Vault.Fallback.Commit, Version = Vault.Fallback.ServerVersion,
            ServerApi = Vault.Fallback.Api, Host = Vault.Fallback.Host, Pair = null };
        v.State.Packages.Insert(0, fallbackPackage);
        var after = Model();
        var expected = v.Builds().Select(b => new {
            b.Commit, b.Date, b.Title, b.Stock, b.Simulator, b.Api, b.Game, b.Go, b.ServerVersion, b.Release, b.Compatibility, b.Host,
            resourceTags = v.ResourceTags(b).ToArray(),
            clientReady = false, serverReady = b.Commit == commit || b.Commit == fallbackPackage.Source,
            clientAvailable = v.CanPrepare(b, true), serverAvailable = v.CanPrepare(b, false)
        });
        Expect(JsonElement.DeepEquals(after.GetProperty("builds"), JsonSerializer.SerializeToElement(expected, Disk.Json)) &&
            before.GetProperty("compatibleBuilds").EnumerateArray().Select(x => x.GetString()).SequenceEqual([ready!.Id]) &&
            after.GetProperty("compatibleBuilds").EnumerateArray().Select(x => x.GetString()).SequenceEqual([ready.Id, fallbackPackage.Id]),
            "model preserves build order and compatible package ids");
    }
}
