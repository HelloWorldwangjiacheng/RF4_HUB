namespace Rf4Hub;

internal static class GitHubSource
{
    private static readonly string[] MirroredHosts = ["github.com", "api.github.com", "raw.githubusercontent.com"];

    internal static string NormalizeMirror(string? value)
    {
        var mirror = (value ?? "").Trim();
        if (mirror.Length == 0) return "";
        Require(mirror.Length <= 200 && !mirror.Any(char.IsControl), "更新镜像地址无效。");
        var placeholders = mirror.Split("{url}", StringSplitOptions.None).Length - 1;
        Require(placeholders <= 1, "更新镜像地址无效。");
        if (placeholders == 0)
            Require(!mirror.Contains('?') && !mirror.Contains('#'), "更新镜像地址无效。");
        var probe = Apply(mirror, "https://github.com/OpenFisherCommunity/RF4_HUB/releases/download/v1/file.zip");
        Require(Uri.TryCreate(probe, UriKind.Absolute, out var uri) && uri.Scheme == Uri.UriSchemeHttps &&
            uri.IsDefaultPort && string.IsNullOrEmpty(uri.UserInfo) && uri.Fragment == "", "更新镜像地址无效。");
        return mirror;
    }

    private static string Apply(string mirror, string url)
    {
        if (!mirror.Contains("{url}", StringComparison.Ordinal))
            return mirror.TrimEnd('/') + "/" + url;
        var placeholder = mirror.IndexOf("{url}", StringComparison.Ordinal);
        var query = mirror.IndexOf('?');
        var replacement = query >= 0 && placeholder > query ? Uri.EscapeDataString(url) : url;
        return mirror.Replace("{url}", replacement, StringComparison.Ordinal);
    }

    internal static string? Mirror(string mirror, string url)
    {
        if (string.IsNullOrWhiteSpace(mirror) || !Uri.TryCreate(url, UriKind.Absolute, out var uri) ||
            !MirroredHosts.Contains(uri.Host, StringComparer.OrdinalIgnoreCase)) return null;
        try { return Apply(NormalizeMirror(mirror), url); }
        catch (HubError) { return null; }
    }

    internal static IEnumerable<string> ApiUrls(string mirror, string official, bool mirrorFirst = false)
    {
        var alternative = Mirror(mirror, official);
        if (mirrorFirst && alternative != null) yield return alternative;
        yield return official;
        if (!mirrorFirst && alternative != null) yield return alternative;
    }

    internal static IEnumerable<string> DownloadUrls(string mirror, params string[] official)
    {
        var seen = new HashSet<string>(StringComparer.Ordinal);
        if (!string.IsNullOrWhiteSpace(mirror))
            foreach (var url in official)
                if (Mirror(mirror, url) is { } alternative && seen.Add(alternative)) yield return alternative;
        foreach (var url in official)
            if (seen.Add(url)) yield return url;
    }

    // Try each distinct source at least once. A short list cycles to three attempts.
    // Callers decide which failures allow a retry and how to handle partial files.
    internal static IEnumerable<(string Url, bool IsMirror, int Number, bool IsLast)> DownloadAttempts(
        string mirror, params string[] official)
    {
        var urls = DownloadUrls(mirror, official).ToArray();
        if (urls.Length == 0) yield break;
        int count = Math.Max(3, urls.Length);
        for (int i = 0; i < count; i++)
        {
            var url = urls[i % urls.Length];
            yield return (url, !official.Contains(url, StringComparer.Ordinal), i + 1, i + 1 == count);
        }
    }

    internal static bool SafeRedirect(Uri uri) => uri.IsAbsoluteUri && uri.Scheme == Uri.UriSchemeHttps &&
        uri.IsDefaultPort && string.IsNullOrEmpty(uri.UserInfo);
}
