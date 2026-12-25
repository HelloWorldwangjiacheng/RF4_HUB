namespace Rf4Hub;

public sealed partial class Vault
{
    public void Enqueue(string id, Setup setup)
    {
        var w = State.World(id);
        var plan = CheckPlan(setup, id);
        Require(plan.Client.Count + plan.Server.Count > 0, "没有需要加入队列的改动。");
        Require(!State.Pending.Any(x => x.WorldId == id), "此环境已有等待中的搭配，请先在任务页确认或取消。");
        State.Pending.Add(new(id, Now(), setup));
        Commit("等待应用搭配", w.Name, id);
    }
    public void Dequeue(string id)
    {
        Require(State.Pending.RemoveAll(x => x.WorldId == id) > 0, "此任务已经处理。");
        Commit("取消等待", State.World(id).Name, id);
    }
    public void RemoveWorld(string id, string confirmation, Work work)
    {
        var w = State.World(id);
        Require(w.Name == confirmation, "请准确输入要移除的环境名称。");
        EnsureOffline(id);
        if (State.ResourceWorld == id)
            ReturnAssets();
        if (HasSave(id))
            Backup(id, work);
        else if (Directory.Exists(Combine(WorldPath(id), "server", "data")))
            Require(!Disk.Files(Combine(WorldPath(id), "server", "data")).Any(), "此环境含未识别进度，请先归档并确认存档。");
        var root = WorldPath(id);
        if (SoloLogin(id) is { } profile) DeleteFavorite(profile.Id);
        State.Pending.RemoveAll(x => x.WorldId == id);
        State.Worlds.Remove(w);
        if (State.SelectedWorldId == id) State.SelectedWorldId = null;
        State.Snapshots.RemoveAll(s => s.WorldId == id);
        Commit("移除环境", w.Name + " · 保留存档备份");
        Disk.Remove(Root, root);
    }
    public void ReleaseItem(string id)
    {
        Require(!State.AllSetups().Any(s => Library.Uses(s, id)), "仍有环境、备份或快照引用该组件。");
        bool client = State.Bases.Exists(x => x.Id == id);
        var path = Location(client ? "bases" : "packages", id);
        var label = client ? State.Base(id).Version : State.Package(id).Label;
        var unusedAssets = client ? PoolReferences().Where(k => k.Value.All(x => x == id)).Select(k => k.Key).ToArray() : [];
        foreach (var file in unusedAssets)
            Disk.NoLinks(file);
        State.Bases.RemoveAll(x => x.Id == id);
        State.Packages.RemoveAll(x => x.Id == id);
        Commit("移除闲置组件", label);
        Disk.Remove(Root, path);
        foreach (var file in unusedAssets)
            File.Delete(file);
    }
    public void RemoveBackup(string id, string confirmation)
    {
        var record = State.Backups.Single(x => x.Id == id);
        Require(confirmation == record.Name, "请准确输入备份中的环境名称。");
        State.Backups.Remove(record);
        Commit("删除存档备份", record.Name);
        Disk.Remove(Root, Location("saves", id));
    }
    public void ForgetSnapshot(string id)
    {
        Require(State.Snapshots.RemoveAll(x => x.Id == id) == 1, "快照不存在。");
        Commit("移除历史搭配", "当前文件与存档保持不变");
    }
    public void Preferences(Preferences prefs)
    {
        Require(Appearance.Current.Themes.Any(t => t.Id == prefs.Theme), "未知主题。");
        Require(Appearance.Current.Layouts.Any(t => t.Id == prefs.Layout), "未知布局。");
        Require(prefs.KeepBackups is 0 or 3 or 5 or 10, "未知备份保留策略。");
        Require(prefs.Language is "" or "zh" or "en" or "fr" or "ru" or "pt", "未知语言。");
        // Designs are inert JSON. The frontend owns the visual grammar; keep library writes bounded.
        var designs = prefs.LocalThemes ?? [];
        Require(designs.Length <= 64, "本地主题已达 64 个，请先删除不需要的主题。");
        var ids = new HashSet<string>();
        foreach (var design in designs)
        {
            Require(design.ValueKind == JsonValueKind.Object && design.GetRawText().Length <= 8192 &&
                design.TryGetProperty("id", out var key) && key.ValueKind == JsonValueKind.String &&
                key.GetString() is { Length: > 0 and <= 48 } id && ids.Add(id), "主题标识重复或无效。");
        }
        Require(prefs.LocalTheme == "" || ids.Contains(prefs.LocalTheme), "未知主题。");
        ThemeBundle.CheckPreferences(prefs);
        prefs = prefs with { UpdateMirror = GitHubSource.NormalizeMirror(prefs.UpdateMirror) };
        var previous = State.Preferences;
        if (prefs.LocalResourcesOnly)
            prefs = prefs with { CheckUpdates = false, InstallUpdates = false };
        else
            prefs = prefs with { CheckUpdates = prefs.InstallUpdates };
        State.Preferences = prefs with { ThemeSelected = true };
        var checkedAt = State.StableCheckedAt;
        if (previous.UpdateMirror != prefs.UpdateMirror) State.StableCheckedAt = null;
        try { Commit(); }
        catch { State.Preferences = previous; State.StableCheckedAt = checkedAt; throw; }
    }
    private IEnumerable<string> RemovableDownloads() => Disk.Files(Combine(Root, "downloads"))
        .Where(file => GetExtension(file) is ".zip" or ".part");
    public long DownloadSize() => RemovableDownloads().Sum(file => new FileInfo(file).Length);
    public void ClearDownloads()
    {
        foreach (var file in RemovableDownloads().ToArray())
            File.Delete(file);
        State.ModReceipts.Clear();
        Commit("清理下载缓存", "已安装内容仍然可用");
    }
}
