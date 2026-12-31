using System.Text.RegularExpressions;
using System.Security.Cryptography;

namespace Rf4Hub;

public sealed partial class Vault
{
    internal HttpClient ModFeed { get; init; } = Http;
    public record ModAsset(long AssetId, string Name, string Tag, long Bytes, string Sha256, string? BundledCommit = null);
    public record ModReceipt(string Id, string Version, string Repo, ModAsset Asset);

    private ModAsset? CachedMod(CommunityMod item, Work work)
    {
        var receipt = State.ModReceipts.Find(r => r.Id == item.Id && r.Version == item.Version && r.Repo == item.Repo);
        if (receipt?.Asset is not { BundledCommit: null, Sha256.Length: 64 } asset ||
            asset.Bytes is <= 0 or > ModImport.ZipBytes || !asset.Sha256.All(char.IsAsciiHexDigit)) return null;
        var file = Disk.Child(Combine(Root, "downloads"), "mod-" + asset.Sha256 + ".zip");
        Disk.NoLinks(file);
        return File.Exists(file) && new FileInfo(file).Length == asset.Bytes &&
            Disk.Transfer(file,null,asset.Name,work,"校验缓存").Sha256 == asset.Sha256 ? asset : null;
    }

    // Only load pinned samples embedded by our release build. Community catalog
    // updates must never select a different version or execute a build script.
    public const string PortraitId = "community.rf4hub.local-portrait";
    private static readonly Lazy<Dictionary<string, ModAsset>> SampleAssets = new(() =>
    {
        var results = new Dictionary<string, ModAsset>();
        var assembly = typeof(Vault).Assembly;
        foreach (var key in new[] { "community.ofcm.remote-shop-1.0.1", "community.ofcm.map-teleport-1.0.1", "community.ofcm.skip-intro-1.3.1", PortraitId + "-1.0.0" })
        {
            var file = key + ".zip";
            using var stream = assembly.GetManifestResourceStream("Samples." + file);
            if (stream == null)
                continue;
            results[key] = new(0, file, "OFCM · " + FrameworkPin[..7], stream.Length,
                Convert.ToHexStringLower(SHA256.HashData(stream)), FrameworkPin);
        }
        return results;
    });
    public static ModAsset? Sample(CommunityMod item) =>
        item.Repo.TrimEnd('/') == "https://github.com/OpenFisherCommunity/" + (item.Id == PortraitId ? "RF4_HUB" : "OFCM") &&
        item.ApiVersion == OfcmVersion && item.Sides.Contains("client") &&
        item.Sides.Any(x => x.StartsWith("server", StringComparison.Ordinal)) == (item.Id is not ("community.ofcm.skip-intro" or PortraitId))
            ? SampleAssets.Value.GetValueOrDefault(item.Id + "-" + item.Version) : null;

    // Keep the Hub-owned entry through catalog refreshes and library upgrades.
    private void IncludePortrait()
    {
        var file = Combine(Catalog, "mods", "community.json");
        if (!File.Exists(file)) return;
        var entry = Disk.Read<List<CommunityMod>>(file).SingleOrDefault(x => x.Id == PortraitId);
        State.Community.RemoveAll(x => CI.Equals(x.Id, PortraitId));
        if (entry != null && Sample(entry) != null) State.Community.Insert(0, entry);
    }

    public Dictionary<string, ModAsset> BundledMods() => State.Community
        .Where(x => Sample(x) != null).DistinctBy(x => x.Id).ToDictionary(x => x.Id, x => Sample(x)!);

    private CommunityMod Listed(string id)
    {
        var item = State.Community.SingleOrDefault(m => m.Id == id);
        Require(item != null && ValidRepo(item.Repo) && Regex.IsMatch(item.Repo,
            @"^https://github\.com/[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+/?$"), "请刷新社区名录后重试。");
        return item!;
    }
    private static string AuthorApi(CommunityMod item) =>
        "https://api.github.com/repos" + new Uri(item.Repo).AbsolutePath.TrimEnd('/') + "/releases";

    public async Task<List<ModAsset>> FindModAssets(string id, Work work)
    {
        var item = Listed(id);
        if (Sample(item) is { } sample)
            return [sample];
        work.RequireInternet();
        work.Report("查询作者发布的 ZIP");
        using var timer = CancellationTokenSource.CreateLinkedTokenSource(work.Token);
        timer.CancelAfter(TimeSpan.FromSeconds(18));
        byte[]? bytes = null;
        foreach (var url in GitHubSource.ApiUrls(State.Preferences.UpdateMirror, AuthorApi(item) + "?per_page=30"))
        {
            using var attempt = CancellationTokenSource.CreateLinkedTokenSource(timer.Token);
            attempt.CancelAfter(TimeSpan.FromSeconds(7));
            try
            {
                using var response = await ModFeed.GetAsync(url, HttpCompletionOption.ResponseHeadersRead, attempt.Token);
                response.EnsureSuccessStatusCode();
                await response.Content.LoadIntoBufferAsync(6 << 20, attempt.Token);
                bytes = await response.Content.ReadAsByteArrayAsync(attempt.Token);
                break;
            }
            catch (Exception e) when (!timer.IsCancellationRequested &&
                e is HttpRequestException or TaskCanceledException or IOException) { }
        }
        Require(bytes != null, "无法读取作者发布版本。");
        using var doc = JsonDocument.Parse(bytes);
        var results = new List<ModAsset>();
        foreach (var release in doc.RootElement.EnumerateArray())
        {
            if (release.GetProperty("draft").GetBoolean())
                continue;
            var tag = release.GetProperty("tag_name").GetString() ?? "";
            foreach (var file in release.GetProperty("assets").EnumerateArray())
            {
                var name = file.GetProperty("name").GetString() ?? "";
                var size = file.GetProperty("size").GetInt64();
                if (!name.EndsWith(".zip", StringComparison.OrdinalIgnoreCase) || size is <= 0 or > ModImport.ZipBytes)
                    continue;
                if (!Regex.IsMatch(tag + " " + name, @"(?<![0-9.])" + Regex.Escape(item.Version) + @"(?![0-9]|\.[0-9])"))
                    continue;
                if (!file.TryGetProperty("digest", out var d) || d.GetString() is not string digest ||
                    !Regex.IsMatch(digest, "^sha256:[0-9a-f]{64}$"))
                    continue;
                results.Add(new(file.GetProperty("id").GetInt64(), name, tag, size, digest[7..]));
            }
        }
        return results;
    }

    public async Task<Package> AcquireMod(string id, ModAsset selected, Work work)
    {
        var item = Listed(id);
        Require((await FindModAssets(id, work)).Contains(selected), "发布文件发生变化，请重新选择。");
        var result = ImportMod(await ModArchive(item, selected, work), work, item);
        if (selected.BundledCommit == null)
        {
            State.ModReceipts.RemoveAll(r => r.Id == id && r.Version == item.Version);
            State.ModReceipts.Insert(0, new(id, item.Version, item.Repo, selected));
            if (State.ModReceipts.Count > 500) State.ModReceipts.RemoveRange(500, State.ModReceipts.Count - 500);
            Commit();
        }
        return result;
    }

    // Read the same immutable archive for dependency inspection and installation.
    private async Task<string> ModArchive(CommunityMod item, ModAsset selected, Work work)
    {
        Require(selected.Bytes is > 0 and <= ModImport.ZipBytes && selected.Sha256.Length == 64 &&
            selected.Sha256.All(char.IsAsciiHexDigit), "作者发布包校验失败，已停止导入。");
        var cached = Disk.Child(Combine(Root, "downloads"), "mod-" + selected.Sha256 + ".zip");
        Disk.NoLinks(cached);
        if (File.Exists(cached) && new FileInfo(cached).Length == selected.Bytes && Disk.Sha(cached) == selected.Sha256)
            return cached;
        if (selected.BundledCommit == null) work.RequireInternet();
        var path = ChangeExtension(cached, "part");
        Disk.NoLinks(path);
        if (File.Exists(path) && (selected.BundledCommit != null || new FileInfo(path).Length > selected.Bytes))
            File.Delete(path);
        Disk.Space(Root, selected.Bytes - (File.Exists(path) ? new FileInfo(path).Length : 0));
        if (selected.BundledCommit != null)
        {
            work.Report("提取随附示例 · " + item.Name);
            using var input = typeof(Vault).Assembly.GetManifestResourceStream("Samples." + selected.Name)
                ?? throw new HubError("随附示例不可用，请重新解压 Hub。");
            await using var output = new FileStream(path, FileMode.CreateNew, FileAccess.Write, FileShare.None);
            await input.CopyToAsync(output, work.Token);
        }
        else
        {
            var release = new ServerRelease(item.Version, "", selected.Name, selected.Bytes, selected.Sha256);
            var official = new List<string> { AuthorApi(item) + "/assets/" + selected.AssetId };
            if (!string.IsNullOrEmpty(selected.Tag))
                official.Add("https://github.com" + new Uri(item.Repo).AbsolutePath.TrimEnd('/') +
                    "/releases/download/" + selected.Tag + "/" + selected.Name);
            Exception? last = null;
            foreach (var attempt in GitHubSource.DownloadAttempts(State.Preferences.UpdateMirror, official.ToArray()))
            {
                try
                {
                    await Fetch(attempt.Url, path, release, work, "下载 MOD", ModFeed);
                    var length = new FileInfo(path).Length;
                    if (length != selected.Bytes)
                    {
                        if (length > selected.Bytes) File.Delete(path);
                        throw new IOException("下载未完成，请重试。");
                    }
                    if (Disk.Sha(path) != selected.Sha256)
                    {
                        File.Delete(path);
                        if (attempt.IsMirror && !attempt.IsLast) continue;
                        throw new HubError("作者发布包校验失败，已停止导入。");
                    }
                    last = null;
                    break;
                }
                catch (Exception e) when (!work.Token.IsCancellationRequested &&
                    e is IOException or HttpRequestException or TaskCanceledException or HubError)
                {
                    last = e;
                    if (e is HubError)
                    {
                        if (File.Exists(path)) File.Delete(path);
                        if (!attempt.IsMirror || attempt.IsLast) throw;
                        continue;
                    }
                    if (attempt.IsLast) break;
                    await Task.Delay(400 * attempt.Number, work.Token);
                }
            }
            if (last != null) throw last as HubError ?? new HubError("社区发布页连接中断，已保留可续传的部分。");
        }
        Require(new FileInfo(path).Length == selected.Bytes, "社区 MOD 下载中断，已保留可续传的部分。");
        if (Disk.Sha(path) != selected.Sha256)
        {
            File.Delete(path);
            throw new HubError("作者发布包校验失败，已停止导入。");
        }
        File.Move(path, cached, true);
        return cached;
    }
}
