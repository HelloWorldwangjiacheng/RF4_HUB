using System.Text.RegularExpressions;
namespace Rf4Hub;

public sealed record OfcmFile(long Id, long Bytes, string Sha256);
public sealed record OfcmRelease(string Tag, bool Preview, OfcmFile Client, OfcmFile Overlay, bool Archived = false, OfcmFile? Server = null, OfcmFile? Manifest = null, OfcmFile? Interop = null)
{
    internal const string Player = "OFCM-Client-win-x64.zip", Patch = "OFCM-ServerOverlay.zip", ServerBinary = "OFCM-Server-win-x64.zip", Contract = "ofcm-compatibility.json";
    internal const string InteropName = "ofcm-interop-win-x64-" + Vault.GameVersion + ".zip";
    internal static bool Valid(OfcmFile file) => file is { Id: > 0, Bytes: > 0 and <= 268435456 } && ServerResources.Digest(file.Sha256);
    internal bool Matches(string commit) => Valid(Client) && Valid(Overlay) && Client.Id != Overlay.Id &&
        ((Server == null && Manifest == null) || (Server != null && Valid(Server) && Manifest is { Bytes: <= 65536 } &&
            Valid(Manifest) && new[] { Client.Id, Overlay.Id, Server.Id, Manifest.Id }.Distinct().Count() == 4)) &&
        (Interop == null || Valid(Interop) && new[] { Client, Overlay, Server, Manifest }.All(f =>
            f == null || f.Id != Interop.Id && f.Sha256 != Interop.Sha256)) &&
        (Preview ? Tag == "preview-" + commit[..12] : Tag is { Length: <= 32 } && Regex.IsMatch(Tag, @"\Av[0-9]+\.[0-9]+\.[0-9]+\z"));

    internal static OfcmFile? ReadAsset(JsonElement asset)
    {
        if (!asset.TryGetProperty("state", out var state) || state.ValueKind != JsonValueKind.String ||
            state.GetString() != "uploaded" || !asset.TryGetProperty("digest", out var d) || d.ValueKind != JsonValueKind.String ||
            d.GetString() is not { Length: 71 } digest || !digest.StartsWith("sha256:", StringComparison.Ordinal) ||
            !asset.TryGetProperty("id", out var id) || id.ValueKind != JsonValueKind.Number || !id.TryGetInt64(out var assetId) ||
            !asset.TryGetProperty("size", out var size) || size.ValueKind != JsonValueKind.Number || !size.TryGetInt64(out var bytes)) return null;
        var file = new OfcmFile(assetId, bytes, digest[7..]);
        return Valid(file) ? file : null;
    }
    internal static OfcmRelease? Parse(JsonElement row, out string commit)
    {
        commit = "";
        if (row.GetProperty("draft").GetBoolean()) return null;
        var tag = row.GetProperty("tag_name").GetString() ?? "";
        var preview = row.GetProperty("prerelease").GetBoolean();
        commit = row.GetProperty("target_commitish").GetString() ?? "";
        if (!Vault.HashId(commit)) return null;
        var assets = row.GetProperty("assets").EnumerateArray().ToArray();
        bool Has(string name) => assets.Any(a => StringComparer.OrdinalIgnoreCase.Equals(a.GetProperty("name").GetString(), name));
        OfcmFile? Asset(string name)
        {
            var matches = assets.Where(a => StringComparer.OrdinalIgnoreCase.Equals(a.GetProperty("name").GetString(), name)).ToArray();
            return matches.Length == 1 && matches[0].GetProperty("name").GetString() == name ? ReadAsset(matches[0]) : null;
        }
        if (Asset(Player) is not {} client || Asset(Patch) is not {} overlay) return null;
        var server = Asset(ServerBinary);
        var manifest = Asset(Contract);
        var interop = Asset(InteropName);
        if (Has(InteropName) && interop == null ||
            (Has(ServerBinary) || Has(Contract)) && (server == null || manifest == null)) return null;
        var release = new OfcmRelease(tag,preview,client,overlay,Server:server,Manifest:manifest,Interop:interop);
        return release.Matches(commit) ? release : null;
    }
}

internal sealed class ReleaseAssets(string root, string bundleFolder, OfcmRelease? bundled)
{
    internal string ReleasePath(OfcmFile file) => Disk.Child(Combine(root, "downloads"), file.Sha256 + ".zip");
    private IEnumerable<string> AssetCandidates(OfcmFile file)
    {
        if (bundled is {} bundle)
            foreach (var (name, item) in Vault.BundleFiles(bundle))
                if (item.Sha256 == file.Sha256 && item.Bytes == file.Bytes)
                    yield return Disk.Child(bundleFolder, "ofcm/" + name);
        yield return ReleasePath(file);
    }
    internal string? LocalAsset(OfcmFile file, Work? work = null)
    {
        foreach (var path in AssetCandidates(file))
        {
            Disk.NoLinks(path);
            if (File.Exists(path) && new FileInfo(path).Length == file.Bytes &&
                (work == null || Disk.Transfer(path, null, "OFCM", work, "校验缓存").Sha256 == file.Sha256))
                return path;
        }
        return null;
    }
    internal bool Verified(OfcmFile file, Work work) => LocalAsset(file, work) != null;
    private bool Cached(OfcmFile file) => LocalAsset(file) != null;
    internal bool CanPrepare(BuildCatalog catalog, ClientRuntimeSources runtimes, BuildRevision r, bool client) =>
        r.Release is not {} release || catalog.Listed(r) ||
        catalog.Built(client ? "framework" : "enhanced", r) != null ||
        (client ? Cached(release.Client) && (release.Interop == null || Cached(release.Interop) ||
            runtimes.Select(null, build:true, playerOnly:true, water:r.Api == Vault.WaterApi, complete:true).Length > 0)
            : Cached(release.Server ?? release.Overlay));
}

public sealed partial class Vault
{
    // Offline baseline verified against the release inventory shipped at the time of this Hub build.
    internal static readonly BuildRevision PreviewBaseline = new(
        "45553de2d5c56b202eafdbc59953303d09ad1986", "2026-12-13", "preview-45553de2d5c5",
        "v0.1.13", "5cdae93eff49c6944a8e3947fd15652e0dcc13fb", "4.0.25034", OfcmVersion, "1.27.3",
        new("preview-45553de2d5c5",true,
            new(874945204,97958106,"1e98b6b9238db18c2c76e3b956e9a5ccd06dab4c62f9e163e24c033537c835f5"),
            new(874945588,187243,"fd4d47c0d5a5ba82f429483f14003cd202d61700aba6e36e4f54f0a712af0a40")));

    private ReleaseAssets Assets => new(Root, BundleFolder, BundleRevision?.Release);
    public bool CanPrepare(BuildRevision r, bool client) => Assets.CanPrepare(BuildIndex, Runtimes, r, client);

    internal async Task<string> ReleaseZip(BuildRevision revision, bool client, Work work, bool interop = false)
    {
        Require(Supported(revision) && revision.Release != null,"找不到匹配的增强版本，请重新选择。");
        var release=revision.Release;
        var file=interop ? release.Interop : client ? release.Client : release.Server ?? release.Overlay;
        Require(file != null, interop ? "此预览版没有匹配的 interop 组件。" : "找不到发布组件。");
        var name=interop ? OfcmRelease.InteropName : client ? OfcmRelease.Player : release.Server != null ? OfcmRelease.ServerBinary : OfcmRelease.Patch;
        var path = Assets.ReleasePath(file);
        var part=ChangeExtension(path,"part");
        Disk.NoLinks(part);
        if (Assets.LocalAsset(file, work) is {} verified) return verified;
        work.RequireInternet();
        Require(BuildIndex.Listed(revision),
            "此预览版已下架，请选择可用版本。");
        Disk.Space(Root,file.Bytes);
        var meta=new ServerRelease(release.Tag,revision.Game,name,file.Bytes,file.Sha256,file.Id);
        var official=new[] { "https://github.com/OpenFisherCommunity/OFCM/releases/download/"+release.Tag+"/"+name,
            OfcmRepo+"releases/assets/"+file.Id };
        foreach (var attempt in GitHubSource.DownloadAttempts(State.Preferences.UpdateMirror, official))
        {
            work.Token.ThrowIfCancellationRequested();
            try
            {
                await Fetch(attempt.Url,part,meta,work, interop ? "下载客户端互操作组件" : client ? "下载客户端增强包" : release.Server != null ? "下载预编译服务端" : "下载服务端补丁", RevisionFeed);
                if (new FileInfo(part).Length!=file.Bytes) throw new IOException("下载未完成，请重试。");
                if (Disk.Transfer(part,null,name,work,"核对发布摘要").Sha256!=file.Sha256)
                {
                    File.Delete(part);
                    if (attempt.IsMirror && !attempt.IsLast) continue;
                    throw new HubError("增强包摘要不符，请重新检查版本。");
                }
                File.Move(part,path,true);
                return path;
            }
            catch (HubError) when (attempt.IsMirror && !attempt.IsLast)
            {
                if (File.Exists(part)) File.Delete(part);
            }
            catch (Exception e) when (!work.Token.IsCancellationRequested &&
                e is IOException or HttpRequestException or TaskCanceledException)
            {
                if (attempt.IsLast) throw new HubError("增强包下载失败，请检查版本或重试。");
                await Task.Delay(350 * attempt.Number, work.Token);
            }
        }
        throw new InvalidOperationException();
    }
}
