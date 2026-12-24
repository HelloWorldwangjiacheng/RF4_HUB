using Microsoft.Win32.SafeHandles;
using System.Runtime.InteropServices;
using System.Security.Principal;
using System.Security.AccessControl;

namespace Rf4Hub;

internal static class SharedAssets
{
    [StructLayout(LayoutKind.Sequential)]
    internal struct FileIdentity
    {
        public uint Attributes;
        public System.Runtime.InteropServices.ComTypes.FILETIME Created, Accessed, Modified;
        public uint Volume, SizeHigh, SizeLow, Links, IndexHigh, IndexLow;
    }
    [DllImport("kernel32.dll", SetLastError = true)]
    internal static extern bool GetFileInformationByHandle(SafeFileHandle handle, out FileIdentity info);

    // FILE_STANDARD_INFO, FileStandardInfo = 1. AllocationSize reflects
    // cluster rounding, sparse extents and compression, unlike file length.
    [StructLayout(LayoutKind.Sequential)]
    private struct StandardInfo
    {
        public long AllocationSize, EndOfFile;
        public uint NumberOfLinks;
        public byte DeletePending, Directory;
    }

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetFileInformationByHandleEx(SafeFileHandle handle, int infoClass,
        out StandardInfo info, uint size);

    [System.Runtime.Versioning.SupportedOSPlatform("windows")]
    internal static long? GetAllocationSize(SafeFileHandle handle) =>
        GetFileInformationByHandleEx(handle, 1, out var info, (uint)Marshal.SizeOf<StandardInfo>())
            ? info.AllocationSize : null;

    internal static bool SameFile(string a, string b)
    {
        using var first = File.OpenHandle(a, FileMode.Open, FileAccess.Read, FileShare.Read);
        using var second = File.OpenHandle(b, FileMode.Open, FileAccess.Read, FileShare.Read);
        return GetFileInformationByHandle(first, out var left) && GetFileInformationByHandle(second, out var right)
            && left.Links > 1 && (left.Volume, left.IndexHigh, left.IndexLow) == (right.Volume, right.IndexHigh, right.IndexLow);
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool CreateHardLink(string name, string existing, IntPtr security);
    [System.Runtime.Versioning.SupportedOSPlatform("windows")]
    private static FileSystemRights Denied => FileSystemRights.WriteData | FileSystemRights.AppendData;

    public static bool Eligible(string rel, long bytes) => bytes >= 1024 * 1024 &&
        rel.StartsWith("rf4_x64_Data/", StringComparison.OrdinalIgnoreCase) &&
        ((rel.StartsWith("rf4_x64_Data/Data/", StringComparison.OrdinalIgnoreCase) && !HasExtension(rel)) ||
         rel.EndsWith(".resS", StringComparison.OrdinalIgnoreCase) ||
         rel.EndsWith(".resource", StringComparison.OrdinalIgnoreCase) ||
         rel.EndsWith(".assets", StringComparison.OrdinalIgnoreCase) ||
         rel.EndsWith(".mp4", StringComparison.OrdinalIgnoreCase));

    public static bool Protect(string path)
    {
        if (!OperatingSystem.IsWindows())
            return false;
        try
        {
            if (new DriveInfo(GetPathRoot(path)!).DriveFormat != "NTFS")
                return false;
            var info = new FileInfo(path);
            var acl = info.GetAccessControl(AccessControlSections.Access);
            acl.AddAccessRule(new FileSystemAccessRule(new SecurityIdentifier(WellKnownSidType.WorldSid, null), Denied, AccessControlType.Deny));
            info.SetAccessControl(acl);
            return Protected(path);
        }
        catch (Exception e) when (e is IOException or UnauthorizedAccessException or PlatformNotSupportedException) { return false; }
    }
    public static bool Protected(string path)
    {
        if (!OperatingSystem.IsWindows())
            return false;
        var acl = new FileInfo(path).GetAccessControl(AccessControlSections.Access);
        foreach (FileSystemAccessRule rule in acl.GetAccessRules(true, false, typeof(SecurityIdentifier)))
        {
            if (rule.AccessControlType == AccessControlType.Deny && (rule.FileSystemRights & Denied) == Denied &&
               ((SecurityIdentifier)rule.IdentityReference).IsWellKnown(WellKnownSidType.WorldSid))
                return true;
        }
        return false;
    }
    internal static void RequireProtected(string path, FileRecord f)
    {
        Disk.NoLinks(path);
        var info = new FileInfo(path);
        Require(info.Exists && info.Length == f.Bytes && Protected(path),
            "共享资源缺失或写保护异常：" + f.Path);
        if (info.LastWriteTimeUtc.Ticks != f.VerifiedWrite)
            Require(Disk.Sha(path) == f.Sha256, "共享资源校验失败：" + f.Path);
    }

    internal static int LinkExternal(string source, string target)
    {
        if (!OperatingSystem.IsWindows()) return 50; // ERROR_NOT_SUPPORTED
        return CreateHardLink(target, source, IntPtr.Zero) ? 0 : Marshal.GetLastPInvokeError();
    }

    public static bool Link(string source, string target)
    {
        if (!OperatingSystem.IsWindows() || !Protected(source))
            return false;
        Directory.CreateDirectory(GetDirectoryName(target)!);
        return CreateHardLink(target, source, IntPtr.Zero);
    }
}
