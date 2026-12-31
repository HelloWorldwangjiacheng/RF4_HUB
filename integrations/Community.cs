using System.Net;
using System.Net.Http.Headers;
using System.Text.RegularExpressions;

namespace Rf4Hub;

public sealed partial class Vault
{
    private const string Repo = "OpenFisherCommunity/rf4_server_simulator";
    private const string Api = "https://api.github.com/repos/" + Repo;
    private static readonly HttpClient Http = Client();
    private static HttpClient Client()
    {
        var http = new HttpClient(new HttpClientHandler { UseCookies = false, MaxAutomaticRedirections = 5 }) { Timeout = TimeSpan.FromMinutes(4) };
        http.DefaultRequestHeaders.UserAgent.ParseAdd("RF4-Hub/0.1");
        return http;
    }
    internal HttpClient ServerFeed { get; init; } = Http;

    internal static bool PreviewTag(string tag) => tag.StartsWith("preview-", StringComparison.Ordinal);

    internal static bool ValidServerTag(string tag, bool preview)
    {
        if (!preview)
            return Regex.IsMatch(tag, @"\Av[0-9]+\.[0-9]+\.[0-9]+\z") && Version.TryParse(tag[1..], out _);
        return Regex.IsMatch(tag, @"\Apreview-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{7}\z") &&
            DateTime.TryParseExact(tag[8..24], "yyyyMMdd'T'HHmmss'Z'", System.Globalization.CultureInfo.InvariantCulture,
                System.Globalization.DateTimeStyles.None, out _);
    }

    public async Task<List<ServerRelease>> Releases(Work work, bool preview = false)
    {
        work.RequireInternet();
        work.Report("检查社区发布版本");
        using var token = CancellationTokenSource.CreateLinkedTokenSource(work.Token);
        token.CancelAfter(TimeSpan.FromSeconds(30));
        Exception? last = null;
        var official = Api + "/releases?per_page=100";
        var mirror = State.Preferences.UpdateMirror;
        var latest = $"https://github.com/{Repo}/releases/latest/download/rf4ss-compatibility.json";
        var feeds = GitHubSource.ApiUrls(mirror, official, mirrorFirst:true).Select(url => (Url: url, Asset: false));
        if (!preview) feeds = feeds.Concat(GitHubSource.ApiUrls(mirror, latest, mirrorFirst:true).Select(url => (url, true)));
        var tryingAssets = false;
        foreach (var (url, asset) in feeds)
        {
            // API rate limits and long runs of preview builds must not pin new
            // installations to an old offline catalog. Never mask a digest conflict.
            if (asset && !tryingAssets && last is not (HttpRequestException or IOException or OperationCanceledException)) break;
            tryingAssets = asset;
            List<ServerRelease> known;
            try
            {
                using var attempt = CancellationTokenSource.CreateLinkedTokenSource(token.Token);
                attempt.CancelAfter(TimeSpan.FromSeconds(asset ? 12 : 8));
                if (asset) known = await LatestServerAssets(url, url == latest ? "" : mirror, attempt.Token);
                else
                {
                    var bytes = await ReleaseMetadata(url, 6 << 20, attempt.Token);
                    using var doc = Contracts.Parse(bytes);
                    Require(doc.RootElement.ValueKind == JsonValueKind.Array, "无法读取社区发布版本。");
                    known = await ReadServerReleases(doc, preview, url != official, token.Token);
                }
            }
            catch (Exception e) when (!work.Token.IsCancellationRequested &&
                e is HttpRequestException or OperationCanceledException or IOException or JsonException or
                    InvalidOperationException or KeyNotFoundException or FormatException or OverflowException or HubError)
            {
                last = e;
                if (token.IsCancellationRequested) break;
                continue;
            }
            work.Token.ThrowIfCancellationRequested();
            State.Releases.Clear();
            State.Releases.AddRange(known.OrderByDescending(x => Version.TryParse(x.Tag[1..], out var v) ? v : null)
                .ThenByDescending(x => x.Tag, StringComparer.Ordinal));
            State.CheckedAt = Now();
            if (!preview) State.StableCheckedAt = State.CheckedAt;
            Commit("检查服务端更新", preview ? "预览版" : "正式版");
            return State.Releases;
        }
        work.Token.ThrowIfCancellationRequested();
        throw last as HubError ?? new HubError("无法读取社区发布版本。");
    }

    private async Task<List<ServerRelease>> ReadServerReleases(JsonDocument doc, bool preview,
        bool preferMirror, CancellationToken token)
    {
        var known = State.Releases.ToList();
        var found = false;
        foreach (var release in doc.RootElement.EnumerateArray())
        {
            if (release.GetProperty("draft").GetBoolean() || release.GetProperty("prerelease").GetBoolean() != preview)
                continue;
            string tag = release.GetProperty("tag_name").GetString() ?? "";
            if (!ValidServerTag(tag, preview))
                continue;
            var old = known.Find(x => x.Tag == tag);
            var legacy = "rf4_server_simulator-" + tag + "-windows-amd64.zip";
            var prefix = "RF4SS-Core-" + tag + "-game-";
            ServerRelease? full = null, core = null;
            OfcmFile? manifest = null;
            foreach (var file in release.GetProperty("assets").EnumerateArray())
            {
                var name = file.GetProperty("name").GetString() ?? "";
                if (name == "rf4ss-compatibility.json")
                {
                    Require(manifest == null, Contracts.Error);
                    manifest = OfcmRelease.ReadAsset(file);
                    Require(manifest is { Bytes: <= 65536 }, Contracts.Error);
                    continue;
                }
                // GitHub also lists the adjacent .zip.sha256 file as a release asset.
                bool isCore = name.StartsWith(prefix, StringComparison.Ordinal) && name.EndsWith(".zip", StringComparison.Ordinal);
                if (!isCore && name != legacy) continue;
                var hash = file.TryGetProperty("digest", out var d) ? d.GetString() ?? "" : "";
                var size = file.GetProperty("size").GetInt64();
                if (!Regex.IsMatch(hash, @"\Asha256:[a-f0-9]{64}\z") || size <= 0 || size > 512L << 20)
                {
                    Require(!isCore, "服务发布信息无效，请重新检查版本。");
                    continue;
                }
                var id = file.GetProperty("id").GetInt64();
                if (isCore)
                {
                    var match = Regex.Match(name[prefix.Length..], @"\A(4\.\d+\.\d{4,6})-([0-9a-f]{40})\.zip\z");
                    var commit = match.Groups[2].Value;
                    Require(core == null && match.Success && (!preview || commit.StartsWith(tag[^7..], StringComparison.Ordinal)),
                        "服务构建信息与已验证的发布记录不一致。");
                    core = new(tag, match.Groups[1].Value, name, size, hash[7..], id, commit);
                }
                else
                {
                    Require(full == null, "服务发布信息无效，请重新检查版本。");
                    full = new(tag, "", name, size, hash[7..], id);
                }
            }
            if (core == null && full == null) continue;
            var version = core?.GameVersion ?? old?.GameVersion ?? Regex.Match(
                release.GetProperty("body").GetString() ?? "", @"客户端版本[^\d\r\n]{0,15}(4\.\d+\.\d{4,6})(?!\d)").Groups[1].Value;
            if (version.Length == 0) continue;
            var standalone = full == null ? null : new StandaloneArchive(full.Name, full.Bytes, full.Sha256);
            if (old != null)
            {
                var prior = old.CoreCommit == null ? new StandaloneArchive(old.Name, old.Bytes, old.Sha256) : old.Standalone;
                Require(old.GameVersion == version && (prior == null || standalone == null || prior == standalone) &&
                    (old.CoreCommit == null || core != null && old.Name == core.Name && old.Bytes == core.Bytes &&
                        old.Sha256 == core.Sha256 && old.CoreCommit == core.CoreCommit),
                    "已知发布包的摘要发生变化，保留旧版本，请查看上游发布记录。");
                standalone ??= prior;
                known.Remove(old);
            }
            var candidate = core != null ? core with { Standalone = standalone } : full! with { GameVersion = version };
            Require(old?.Manifest == null || old.Manifest == manifest, Contracts.Error);
            Require(old?.Host == null || manifest != null, Contracts.Error);
            if (manifest != null)
            {
                Require(manifest.Id != core?.AssetId && manifest.Id != full?.AssetId, Contracts.Error);
                var host = old?.Manifest == manifest ? old.Host : null;
                if (host == null)
                {
                    using var data = await Contracts.Download(ServerFeed, Api + "/", manifest, token,
                        State.Preferences.UpdateMirror, preferMirror);
                    host = Contracts.ReleaseHost(data.RootElement, candidate);
                }
                Require(old?.Host == null || old.Host == host, Contracts.Error);
                candidate = candidate with { Host=host, Manifest=manifest };
            }
            known.Add(candidate);
            found = true;
        }
        // An empty mirror response must not make the offline seed look current.
        if (!preview && !found) throw new HttpRequestException("No stable release on the first page.");
        return known;
    }
    public async Task<List<CommunityMod>> RefreshCommunity(Work work)
    {
        work.RequireInternet();
        work.Report("更新社区名录");
        byte[]? bytes = null;
        foreach (var url in GitHubSource.DownloadUrls(State.Preferences.UpdateMirror,
            "https://raw.githubusercontent.com/OpenFisherCommunity/OFCM/main/community-mods/mods.json"))
        {
            using var attempt = CancellationTokenSource.CreateLinkedTokenSource(work.Token);
            attempt.CancelAfter(TimeSpan.FromSeconds(15));
            try
            {
                bytes = await ServerFeed.GetByteArrayAsync(url, attempt.Token);
                break;
            }
            catch (Exception e) when (!work.Token.IsCancellationRequested &&
                e is HttpRequestException or TaskCanceledException or IOException) { }
        }
        Require(bytes != null, "没有可读取的社区名录。");
        Require(bytes.Length < 2 << 20, "名录过大。");
        using var doc = JsonDocument.Parse(bytes);
        Require(doc.RootElement.GetProperty("schema").GetInt32() == 1, "社区名录格式已更新。");
        var mods = doc.RootElement.GetProperty("mods").Deserialize<List<CommunityMod>>(Disk.Json);
        Require(mods is { Count: > 0 and <= 5000 }, "没有可读取的社区名录。");
        var valid = mods.Where(x => x.Name != null && ValidRepo(x.Repo) && x.Sides is {Length: > 0} &&
            x.Sides.All(side => side != null) && !string.IsNullOrEmpty(x.Id) && !string.IsNullOrEmpty(x.Version))
            .DistinctBy(x=>x.Id).ToList();
        Require(valid.Count > 0, "未找到有效条目，保留已有名录。");
        State.Community.Clear();
        State.Community.AddRange(valid);
        IncludePortrait();
        State.CatalogTime = Now();
        Commit("更新社区名录", $"收录 {State.Community.Count} 项");
        return State.Community;
    }
    public static bool ValidRepo(string? url) => Uri.TryCreate(url, UriKind.Absolute, out var uri) &&
        uri.Scheme == "https" && uri.Host == "github.com" && uri.IsDefaultPort &&
        string.IsNullOrEmpty(uri.UserInfo) && uri.Segments.Length >= 3;
    public long PartialSize(ServerRelease release)
    {
        var path = Disk.Child(Combine(Root, "downloads"), release.Sha256 + ".part");
        Disk.NoLinks(path);
        return File.Exists(path) ? new FileInfo(path).Length : 0;
    }
    public async Task<Package> Download(string tag, Work work)
    {
        var release = State.Releases.Single(x => x.Tag == tag);
        var part = Disk.Child(Combine(Root, "downloads"), release.Sha256 + ".part");
        var final = ChangeExtension(part, "zip");
        Disk.NoLinks(part);
        Disk.NoLinks(final);
        if (File.Exists(final) && Disk.Sha(final) == release.Sha256)
            return ImportServer(final, work, release);
        var official = new List<string>();
        if (release.AssetId > 0)
            official.Add(Api + "/releases/assets/" + release.AssetId);
        official.Add("https://github.com/" + Repo + "/releases/download/" + tag + "/" + release.Name);
        Disk.Space(Root, release.Bytes);
        foreach (var attempt in GitHubSource.DownloadAttempts(State.Preferences.UpdateMirror, official.ToArray()))
        {
            work.Report(attempt.Number == 1 ? "连接社区发布页" : "重新连接下载", 0, release.Bytes, tag);
            try
            {
                await Fetch(attempt.Url, part, release, work, client:ServerFeed);
                if (new FileInfo(part).Length != release.Bytes) throw new IOException("下载未完成，请重试。");
                if (Disk.Transfer(part, null, release.Name, work, "核对发布摘要").Sha256 != release.Sha256)
                {
                    File.Delete(part);
                    if (!attempt.IsLast) continue;
                    throw new HubError("服务端 SHA-256 不匹配，已丢弃未通过校验的下载。");
                }
                File.Move(part, final, true);
                return ImportServer(final, work, release);
            }
            catch (Exception e) when (!work.Token.IsCancellationRequested &&
                e is IOException or HttpRequestException or TaskCanceledException)
            {
                if (attempt.IsLast) break;
                await Task.Delay(400 * attempt.Number, work.Token);
            }
            catch (HubError) when (!work.Token.IsCancellationRequested &&
                attempt.IsMirror && !attempt.IsLast)
            {
                if (File.Exists(part)) File.Delete(part);
            }
        }
        throw new HubError("社区发布页连接中断，已保留可续传的部分。");
    }

    private static async Task Fetch(string url, string part, ServerRelease rel, Work work, string title = "下载服务端",
        HttpClient? client = null)
    {
        long offset = File.Exists(part) ? new FileInfo(part).Length : 0;
        if (offset == rel.Bytes)
            return;
        work.RequireInternet();
        if (offset > rel.Bytes)
            offset = 0;
        using var request = new HttpRequestMessage(HttpMethod.Get, url);
        request.Headers.Accept.Add(new MediaTypeWithQualityHeaderValue("application/octet-stream"));
        if (offset > 0)
            request.Headers.Range = new RangeHeaderValue(offset, null);
        // Bound time to first response separately from idle time between chunks.
        using var connect = CancellationTokenSource.CreateLinkedTokenSource(work.Token);
        connect.CancelAfter(TimeSpan.FromSeconds(30));
        using var response = await (client ?? Http).SendAsync(request, HttpCompletionOption.ResponseHeadersRead, connect.Token);
        connect.CancelAfter(Timeout.InfiniteTimeSpan);
        if (response.StatusCode == HttpStatusCode.RequestedRangeNotSatisfiable)
        {
            if (File.Exists(part))
                File.Delete(part);
            throw new IOException("请重新下载。");
        }
        response.EnsureSuccessStatusCode();
        if (response.StatusCode != HttpStatusCode.PartialContent)
            offset = 0;
        else
        {
            var range = response.Content.Headers.ContentRange;
            if (range?.From != offset || range.Unit != "bytes" || range.Length != rel.Bytes || range.To >= rel.Bytes)
                throw new IOException("服务端返回下载区间不符。");
        }
        await using var src = await response.Content.ReadAsStreamAsync(work.Token);
        await using var dest = new FileStream(part, offset > 0 ? FileMode.Append : FileMode.Create, FileAccess.Write, FileShare.Read, 131072, true);
        var source = rel.Tag + " · " + new Uri(url).Host;
        var buffer = new byte[131072];
        using var idle = CancellationTokenSource.CreateLinkedTokenSource(work.Token);
        while (true)
        {
            idle.CancelAfter(TimeSpan.FromSeconds(35));
            var n = await src.ReadAsync(buffer, idle.Token);
            if (n == 0)
                break;
            Require(offset + n <= rel.Bytes, "下载内容超过预期大小。");
            await dest.WriteAsync(buffer.AsMemory(0, n), work.Token);
            work.Report(title, offset += n, rel.Bytes, source);
        }
    }
}
