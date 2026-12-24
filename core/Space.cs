using static Rf4Hub.SharedAssets;
namespace Rf4Hub;

public record SpaceUse(string When, long Unique, long Reused, long Idle, long Recovery, int Scanned, int Unreadable, Dictionary<string, long> Worlds,
    Dictionary<string, long> IdleItems, long Allocated, int Estimated, int SharedFiles, int ExtraLinks, long PooledSavings, int PooledFiles, long ExternalBytes, HistorySpace History);

// Snapshot JSON shares library.json's allocation. It is a size estimate, not a
// separate disk allocation. Backup folders include their verification indexes.
public record HistorySpace(Dictionary<string, long> Backups, Dictionary<string, long> Snapshots,
    Dictionary<string, long> Progress, Dictionary<string, long> NextBackup,
    long UnlistedBackups, long ServerArchives, long Logs, long Repair, long HistoryPackages);

public sealed partial class Vault
{
    // Metadata only, requested via the space page. Count hard links by volume
    // and physical file index, never by content digest or matching filenames.
    public SpaceUse MeasureSpace(Work work)
    {
        var assets = PoolReferences();
        var activeLinks = new Dictionary<string,string>(CI);
        long externalBytes = 0;
        if (State.ResourceWorld is { } active && State.Base(State.World(active).Setup.BaseId) is { Linked:true } linked)
            foreach (var f in Index("bases", linked.Id).Where(x => x.Shared))
                activeLinks[assetFiles.Client(active, f)] = Disk.Child(linked.Source, f.Path);
        long savings = State.Schema >= 2 ? State.Worlds.Sum(w => w.Shared) + State.Bases.Where(b=>b.Linked).Sum(b=>b.SharedBytes) : 0;
        var seen = new Dictionary<(uint Volume, uint High, uint Low), uint>();
        var worlds = State.Worlds.ToDictionary(w => w.Id, _ => 0L);
        var removable = State.Bases.Select(x => x.Id).Concat(State.Packages.Select(p => p.Id))
            .Where(id => !State.AllSetups().Any(s => Library.Uses(s, id))).ToDictionary(id => id, _ => 0L, CI);
        long unique = 0, duplicates = 0, idle = 0, recovery = 0;
        int total = 0, unreadable = 0, estimated = 0, extraLinks = 0;
        var backups = State.Backups.ToDictionary(b => b.Id, _ => 0L, CI);
        var snapshots = State.Snapshots.GroupBy(s => s.WorldId).ToDictionary(g => g.Key,
            g => g.Sum(s => (long)JsonSerializer.SerializeToUtf8Bytes(s, Disk.Json).Length), CI);
        var progress = State.Worlds.ToDictionary(w => w.Id, _ => 0L, CI);
        var nextBackup = State.Worlds.ToDictionary(w => w.Id, _ => 0L, CI);
        var live = State.Worlds.Select(w => w.Setup).Concat(State.Pending.Select(p => p.Setup)).ToArray();
        var historyOnly = State.Packages.Where(p => !removable.ContainsKey(p.Id) &&
            !live.Any(s => Library.Uses(s, p.Id))).Select(p => p.Id).ToHashSet(CI);
        long allocated = 0, unlisted = 0, archives = 0, logs = 0, repair = 0, historyPackages = 0;
        foreach (var file in Disk.Files(Root))
        {
            work.Token.ThrowIfCancellationRequested();
            var rel = Disk.Rel(Root, file);
            if (rel == ".lock")
                continue;
            if (++total % 100 == 0)
                work.Report("按文件标识去重 · " + total + " 个文件");
            try
            {
                using var stream = File.OpenHandle(file, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete);
                long size = RandomAccess.GetLength(stream);
                if (activeLinks.TryGetValue(file,out var original) && File.Exists(original) && OperatingSystem.IsWindows() && SameFile(original,file))
                {
                    externalBytes += size;
                    continue;
                }
                var segments = rel.Split('/', 3);
                string kind = segments[0], id = segments.Length > 1 ? segments[1] : "";
                var unused = kind is "bases" or "packages" && removable.ContainsKey(id);
                long before = allocated;
                bool linkedFile = false;
                if (OperatingSystem.IsWindows())
                {
                    if (!GetFileInformationByHandle(stream, out var info))
                    {
                        unreadable++;
                        continue;
                    }
                    var key = (info.Volume, info.IndexHigh, info.IndexLow);
                    if (info.Links == 1 || !seen.ContainsKey(key))
                    {
                        if (GetAllocationSize(stream) is long allocationSize)
                            allocated += allocationSize;
                        else
                        {
                            estimated++;
                            allocated += size;
                        }
                    }
                    if (info.Links > 1)
                    {
                        linkedFile = true;
                        if (seen.TryAdd(key, 0))
                            unique += size;
                        else
                        {
                            duplicates += size;
                            extraLinks++;
                        }
                        // Free the bytes only if *every* link belongs to the
                        // idle set. Links in other libraries count as retained.
                        if (unused && ++seen[key] == info.Links)
                            idle += size;
                    }
                }
                else
                {
                    allocated += size;
                    estimated++;
                }
                long disk = allocated - before;
                if (kind == "saves")
                {
                    if (backups.ContainsKey(id)) backups[id] += disk;
                    else unlisted += disk;
                }
                else if (kind == "recovery") repair += disk;
                else if (kind == "packages" && historyOnly.Contains(id)) historyPackages += disk;
                else if (kind == "worlds" && segments.Length == 3 && progress.ContainsKey(id))
                {
                    var path = segments[2];
                    if (path.StartsWith("server/data/", StringComparison.OrdinalIgnoreCase)
                        || CI.Equals(path, ItemBindings.BindingPath(State.World(id).Setup)))
                    {
                        if (path.Split('/').Skip(2).SkipLast(1).Any(IsBackupDirectory)) archives += disk;
                        else
                        {
                            progress[id] += disk;
                            nextBackup[id] += size;
                        }
                    }
                    else if (path.StartsWith("server/logs/", StringComparison.OrdinalIgnoreCase) ||
                        path == "diagnostics.json" || path.EndsWith(".log", StringComparison.OrdinalIgnoreCase))
                        logs += disk;
                }
                if (linkedFile) continue;
                unique += size;
                if (assets.TryGetValue(file, out var uses))
                {
                    savings += size * (uses.Count - 1);
                    if (uses.All(removable.ContainsKey))
                    {
                        idle += size;
                        if (uses.Count == 1)
                            removable[uses[0]] += size;
                    }
                    continue;
                }
                if (kind == "worlds" && worlds.ContainsKey(id))
                    worlds[id] += size;
                if (kind == "recovery")
                    recovery += size;
                if (unused)
                {
                    removable[id] += size;
                    idle += size;
                }
            }
            catch (Exception ex) when (ex is IOException or UnauthorizedAccessException) { unreadable++; }
        }
        return new(Now(), unique, duplicates, idle, recovery, total, unreadable, worlds, removable, allocated, estimated, seen.Count, extraLinks, savings, assets.Count, externalBytes,
            new(backups, snapshots, progress, nextBackup, unlisted, archives, logs, repair, historyPackages));
    }
}
