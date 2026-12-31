using System.Net;
using System.Text;
using System.Text.Json;
using Rf4Hub;
using static Scenarios;
using static System.IO.Path;

internal sealed partial class Offline
{
    private sealed class MirrorFeed : HttpMessageHandler
    {
        public Dictionary<string, byte[]> Files = new(StringComparer.Ordinal);
        public Dictionary<string, string> Texts = new(StringComparer.Ordinal);
        public HashSet<string> Fail = new(StringComparer.Ordinal);
        public List<string> Requested = [];
        public List<(string Url, HttpMethod Method)> Methods = [];
        public Dictionary<string, HttpStatusCode> Status = [];

        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken token)
        {
            var url = request.RequestUri!.AbsoluteUri;
            Requested.Add(url);
            Methods.Add((url, request.Method));
            if (Status.TryGetValue(url, out var status)) return Task.FromResult(new HttpResponseMessage(status));
            if (Fail.Contains(url))
                return Task.FromResult(new HttpResponseMessage(HttpStatusCode.ServiceUnavailable));
            if (Texts.TryGetValue(url, out var text))
                return Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK) { Content = new StringContent(text, Encoding.UTF8) });
            if (Files.TryGetValue(url, out var file))
                return Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK) { Content = new ByteArrayContent(file) });
            return Task.FromResult(new HttpResponseMessage(HttpStatusCode.NotFound));
        }
    }

    private void CheckUpdateSources()
    {
        var official = "https://github.com/OpenFisherCommunity/RF4_HUB/releases/download/v0.4.10/RF4-Hub-Desktop-v0.4.10-win-x64.zip";
        Expect(GitHubSource.NormalizeMirror(" https://ghproxy.net/ ") == "https://ghproxy.net/" &&
            GitHubSource.NormalizeMirror("https://mirror.test/?url={url}") == "https://mirror.test/?url={url}",
            "mirror preferences accept HTTPS prefixes and URL templates");
        Fails(() => GitHubSource.NormalizeMirror("http://mirror.test/"), "reject insecure update mirror");
        Fails(() => GitHubSource.NormalizeMirror("https://user:pass@mirror.test/"), "reject credentials in update mirror");
        Fails(() => GitHubSource.NormalizeMirror("https://mirror.test/?url="), "reject query mirror without a URL placeholder");
        Fails(() => GitHubSource.NormalizeMirror("https://mirror.test/{url}/{url}"), "reject duplicate URL placeholders");
        Fails(() => GitHubSource.NormalizeMirror("https://mirror.test/{url}#fragment"), "reject fragments in update mirror");
        Expect(GitHubSource.DownloadUrls("https://ghproxy.net/", official).SequenceEqual([
                "https://ghproxy.net/" + official, official]) &&
            GitHubSource.ApiUrls("https://ghproxy.net/", "https://api.github.com/repos/test").SequenceEqual([
                "https://api.github.com/repos/test", "https://ghproxy.net/https://api.github.com/repos/test"]) &&
            GitHubSource.DownloadUrls("https://ghproxy.net/", "https://go.dev/dl/go.zip")
                .SequenceEqual(["https://go.dev/dl/go.zip"]),
            "GitHub mirror applies to GitHub URLs and preserves official fallback");
        const string mirror = "https://ghproxy.net/";
        var apiAsset = "https://api.github.com/repos/example/release/assets/1";
        Expect(GitHubSource.DownloadAttempts("", official).SequenceEqual([
                (official, false, 1, false), (official, false, 2, false), (official, false, 3, true)]) &&
            GitHubSource.DownloadAttempts(mirror, official, official).SequenceEqual([
                (mirror + official, true, 1, false), (official, false, 2, false), (mirror + official, true, 3, true)]) &&
            GitHubSource.DownloadAttempts(mirror, apiAsset, official).SequenceEqual([
                (mirror + apiAsset, true, 1, false), (mirror + official, true, 2, false),
                (apiAsset, false, 3, false), (official, false, 4, true)]),
            "download attempts cycle one or two sources and visit all four sources");
        // A generated mirror URL can also be an explicitly supplied source.
        Expect(GitHubSource.DownloadAttempts(mirror, official, mirror + official).SequenceEqual([
                (mirror + official, false, 1, false), (official, false, 2, false), (mirror + official, false, 3, true)]),
            "download attempts keep exact official URLs distinct from mirrors");

        var apiQuery = "https://api.github.com/repos/OpenFisherCommunity/OFCM/releases?per_page=8&page=1";
        Expect(GitHubSource.Mirror("https://mirror.test/?url={url}", apiQuery) ==
            "https://mirror.test/?url=" + Uri.EscapeDataString(apiQuery) &&
            GitHubSource.Mirror("https://mirror.test/{url}", apiQuery) == "https://mirror.test/" + apiQuery,
            "URL templates encode query strings and keep path templates intact");

        using var preferences = new Vault(Combine(temp, "update-source-prefs"));
        preferences.Preferences(preferences.State.Preferences with { UpdateMirror = " https://ghproxy.net/ " });
        Expect(preferences.State.Preferences.UpdateMirror == "https://ghproxy.net/",
            "update mirror is normalized when saved");
        Fails(() => preferences.Preferences(preferences.State.Preferences with { UpdateMirror = "http://bad/" }),
            "invalid update mirror is rejected");

        var hash = new string('a', 64);
        var zipName = HubPackage.Name("0.4.10");
        var sidecarName = zipName + ".sha256";
        var sidecar = hash + "  " + zipName + "\n";
        var updateJson = JsonSerializer.Serialize(new
        {
            draft = false, prerelease = false, tag_name = "v0.4.10",
            assets = new object[]
            {
                new { name = zipName, state = "uploaded", size = 100 },
                new { name = sidecarName, state = "uploaded", size = Encoding.ASCII.GetByteCount(sidecar) }
            }
        });
        using var hubFeed = new MirrorFeed();
        hubFeed.Fail.Add("https://api.github.com/repos/OpenFisherCommunity/RF4_HUB/releases/latest");
        hubFeed.Texts["https://ghproxy.test/https://api.github.com/repos/OpenFisherCommunity/RF4_HUB/releases/latest"] = updateJson;
        var mirrorSidecar = "https://ghproxy.test/https://github.com/OpenFisherCommunity/RF4_HUB/releases/download/v0.4.10/" + sidecarName;
        var officialSidecar = "https://github.com/OpenFisherCommunity/RF4_HUB/releases/download/v0.4.10/" + sidecarName;
        hubFeed.Files[mirrorSidecar] = Encoding.ASCII.GetBytes(new string('b', 64) + "  " + zipName + "\n");
        hubFeed.Files[officialSidecar] = Encoding.ASCII.GetBytes(sidecar);
        using var hubHttp = new HttpClient(hubFeed);
        var updates = new HubUpdates(Combine(temp, "hub-mirror"), "0.4.2")
        {
            Metadata = hubHttp,
            Transfer = hubHttp,
            Mirror = "https://ghproxy.test/"
        };
        var update = updates.Check(true).GetAwaiter().GetResult();
        Expect(update is { Status: "available", Latest: "0.4.10", Source: "https://ghproxy.test/" } &&
            hubFeed.Requested[0].StartsWith("https://api.github.com/", StringComparison.Ordinal) &&
            hubFeed.Requested.Any(x => x.StartsWith("https://ghproxy.test/https://api.github.com/", StringComparison.Ordinal)),
            "Hub metadata falls back to the configured mirror");
        Expect(updates.StillPublished("0.4.10", hash).GetAwaiter().GetResult(),
            "Hub sidecar download falls back to the official host when the mirror is corrupt");
        Expect(hubFeed.Requested.Contains(mirrorSidecar) && hubFeed.Requested.Contains(officialSidecar),
            "Hub sidecar tried the configured mirror before the official fallback");

        // Exercise the actual on-disk staging stream, including re-reading the
        // digest before extraction. A valid but incomplete archive must reach Unpack.
        var appRoot = Combine(temp, "mirror-update-stage");
        Put(appRoot, "RF4Hub.exe", "fixture");
        using var bytes = new MemoryStream();
        using (var zip = new System.IO.Compression.ZipArchive(bytes, System.IO.Compression.ZipArchiveMode.Create, true))
            zip.CreateEntry("RF4-Hub/README.md");
        var zipBytes = bytes.ToArray();
        var digest = Convert.ToHexStringLower(System.Security.Cryptography.SHA256.HashData(zipBytes));
        hubFeed.Texts["https://ghproxy.test/https://api.github.com/repos/OpenFisherCommunity/RF4_HUB/releases/latest"] =
            JsonSerializer.Serialize(new { draft = false, prerelease = false, tag_name = "v0.4.10",
                assets = new[] { new { name = zipName, state = "uploaded", size = zipBytes.Length, digest = "sha256:" + digest } } });
        hubFeed.Files[mirrorSidecar[..^7]] = new byte[zipBytes.Length];
        hubFeed.Files[officialSidecar[..^7]] = zipBytes;
        try
        {
            updates.Prepare(appRoot, "0.4.10", null, new()).GetAwaiter().GetResult();
            throw new Exception("incomplete update accepted");
        }
        catch (HubError error) when (error.Message == "更新包内容不完整。")
        {
            Expect(hubFeed.Requested.Contains(officialSidecar[..^7]),
                "staged update digest mismatch retries official ZIP before checking archive contents");
        }

        var serverZip = Combine(temp, "mirror-server.zip");
        var fixture = ServerFixture(serverZip);
        var serverJson = JsonSerializer.Serialize(new[]
        {
            new
            {
                tag_name = fixture.Tag, prerelease = false, draft = false, body = "支持客户端版本：4.0.25034",
                assets = new[]
                {
                    new { id = 1, name = $"rf4_server_simulator-{fixture.Tag}-windows-amd64.zip", size = fixture.Bytes, digest = "sha256:" + fixture.Sha256 }
                }
            }
        });
        using var serverFeed = new MirrorFeed();
        serverFeed.Fail.Add("https://api.github.com/repos/OpenFisherCommunity/rf4_server_simulator/releases?per_page=100");
        serverFeed.Texts["https://ghproxy.test/https://api.github.com/repos/OpenFisherCommunity/rf4_server_simulator/releases?per_page=100"] = serverJson;
        var mirrorAsset = "https://ghproxy.test/https://api.github.com/repos/OpenFisherCommunity/rf4_server_simulator/releases/assets/1";
        var officialAsset = "https://api.github.com/repos/OpenFisherCommunity/rf4_server_simulator/releases/assets/1";
        serverFeed.Files[mirrorAsset] = File.ReadAllBytes(serverZip);
        using var serverHttp = new HttpClient(serverFeed);
        using var serverVault = new Vault(Combine(temp, "mirror-server-vault")) { ServerFeed = serverHttp };
        serverVault.State.Releases.Clear();
        serverVault.Preferences(serverVault.State.Preferences with { UpdateMirror = "https://ghproxy.test/" });
        var releases = serverVault.Releases(new()).GetAwaiter().GetResult();
        const string api = "https://api.github.com/repos/OpenFisherCommunity/rf4_server_simulator/releases?per_page=100";
        const string proxy = "https://ghproxy.test/" + api;
        Expect(releases.Single().Tag == fixture.Tag && serverFeed.Requested.SequenceEqual([proxy]) &&
            serverVault.State.StableCheckedAt != null, "RF4SS stable catalog checks the configured mirror first");
        serverFeed.Fail.Remove(api);
        serverFeed.Texts[api] = serverJson;
        serverFeed.Texts[proxy] = "<html>proxy error</html>";
        serverFeed.Requested.Clear();
        serverVault.Releases(new()).GetAwaiter().GetResult();
        Expect(serverFeed.Requested.SequenceEqual([proxy, api]), "invalid mirror metadata retries the official API");
        serverFeed.Texts[proxy] = "[]";
        serverFeed.Fail.Add(api);
        string? checkedAt = serverVault.State.StableCheckedAt;
        Fails(() => serverVault.Releases(new()).GetAwaiter().GetResult(), "broken feeds report failure");
        Expect(serverVault.State.StableCheckedAt == checkedAt && serverVault.State.Releases.Single().Tag == fixture.Tag,
            "failed refresh preserves verified metadata and freshness");
        var installed = serverVault.Download(fixture.Tag, new()).GetAwaiter().GetResult();
        Expect(installed.Version == fixture.Tag && serverFeed.Requested.Any(x =>
            x == mirrorAsset),
            "RF4SS download uses the configured mirror");

        serverFeed.Files.Remove(mirrorAsset);
        serverFeed.Files[officialAsset] = File.ReadAllBytes(serverZip);
        using var fallbackVault = new Vault(Combine(temp, "fallback-server-vault")) { ServerFeed = serverHttp };
        fallbackVault.State.Releases.Clear();
        fallbackVault.State.Releases.Add(releases.Single());
        fallbackVault.Preferences(fallbackVault.State.Preferences with { UpdateMirror = "https://ghproxy.test/" });
        serverFeed.Requested.Clear();
        var officialInstalled = fallbackVault.Download(fixture.Tag, new()).GetAwaiter().GetResult();
        var mirrorZip = $"https://ghproxy.test/https://github.com/OpenFisherCommunity/rf4_server_simulator/releases/download/{fixture.Tag}/{releases.Single().Name}";
        Expect(officialInstalled.Version == fixture.Tag && serverFeed.Requested.SequenceEqual([mirrorAsset, mirrorZip, officialAsset]),
            "RF4SS download falls back to the official asset after both mirror URLs fail");

        var catalog = JsonSerializer.Serialize(new
        {
            schema = 1,
            mods = new[]
            {
                new
                {
                    id = "demo.mod", name = "Demo", author = "Example",
                    repo = "https://github.com/OpenFisherCommunity/OFCM", version = "1.0.0",
                    apiVersion = Vault.WaterApi, sides = new[] { "client" },
                    categories = Array.Empty<string>(), description = "Example"
                }
            }
        });
        var officialCatalog = "https://raw.githubusercontent.com/OpenFisherCommunity/OFCM/main/community-mods/mods.json";
        var mirrorCatalog = "https://ghproxy.test/" + officialCatalog;
        serverFeed.Fail.Add(officialCatalog);
        serverFeed.Texts[mirrorCatalog] = catalog;
        using var communityVault = new Vault(Combine(temp, "community-mirror")) { ServerFeed = serverHttp, ModFeed = serverHttp };
        communityVault.Preferences(communityVault.State.Preferences with { UpdateMirror = "https://ghproxy.test/" });
        var community = communityVault.RefreshCommunity(new()).GetAwaiter().GetResult();
        Expect(community.Single(x => x.Id == "demo.mod").Version == "1.0.0" && serverFeed.Requested.Contains(mirrorCatalog),
            "community catalog falls back to the configured mirror");

        var authorApi = "https://api.github.com/repos/OpenFisherCommunity/OFCM/releases?per_page=30";
        var mirrorAuthorApi = "https://ghproxy.test/" + authorApi;
        serverFeed.Fail.Add(authorApi);
        serverFeed.Texts[mirrorAuthorApi] = JsonSerializer.Serialize(new[]
        {
            new
            {
                draft = false, tag_name = "v1.0.0",
                assets = new[]
                {
                    new { id = 7L, name = "demo-1.0.0.zip", size = 123L, digest = "sha256:" + new string('d', 64) }
                }
            }
        });
        var assets = communityVault.FindModAssets("demo.mod", new()).GetAwaiter().GetResult();
        Expect(assets.Single().AssetId == 7 && serverFeed.Requested.Contains(mirrorAuthorApi),
            "community mod release lookup falls back to the configured mirror");
    }
}
