// Package dataguard 在调用 seed.exe 迁移前保护 rf4ss 的 data 目录。
//
// 为什么需要它：rf4ss 主库是 WAL 模式，运行过的 data/ 会留下
// rf4server.db-wal 与 rf4server.db-shm。Windows 的文件夹复制是「合并」语义，
// 只覆盖同名文件、不清理由旧版本留下的旁路文件。于是「先启动新版、再把旧版
// data 复制进来」会得到一个 .db 属于旧版、-wal 属于新版的混合目录，SQLite
// 在启动时报 "database disk image is malformed"，用户看到的就是服务起不来。
//
// 实测（2026-12-09，v0.1.12 → v0.1.13）：
//   - 正确顺序（先复制 data、再启动）：迁移 71→91 条全部成功；
//   - 错误顺序（先启动 0.1.13 生成 WAL，再覆盖 .db）：seed 失败并报
//     "malformed database schema (bclp_5089)"。
//
// 因此本包只做三件与 SQLite 无关的文件级操作，不打开、不解析数据库，
// 保持 launcher「只走二进制边界、不读 SQLite」的仓库约定：
//  1. 迁移前把整份 data 目录快照备份（**备份失败即中止迁移**，没有快照就没有回滚）；
//  2. 迁移**确实报库损坏**时才清理与主库不匹配的旁路文件（-wal/-shm）并重试一次；
//     正常重启不会走到这一步，因为 WAL 里可能有已提交但未合并的玩家进度；
//  3. 重试仍失败时用快照回滚，让用户的旧数据回到可再次尝试的状态。
package dataguard

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultKeep 是保留的备份份数：保留最近若干份，够用户回退到升级前。
const DefaultKeep = 3

// sidecarSuffixes 是 SQLite WAL 模式的旁路文件后缀。它们必须与主库一起
// 移动或一起丢弃，单独留下任何一个都会让主库读到不属于自己的页。
var sidecarSuffixes = []string{"-wal", "-shm"}

// Snapshot 是一次 data 目录备份的结果。
type Snapshot struct {
	// Dir 是快照目录的绝对路径。
	Dir string
	// Files 是快照内的文件数。
	Files int
	// Bytes 是快照总字节数。
	Bytes int64
	// HadSidecar 记录原目录是否带 WAL 旁路文件，用于日志说明这次是否清过。
	HadSidecar bool
	// CreatedAt 是快照创建时间。
	CreatedAt time.Time
}

// Manifest 描述一次快照的内容，落在快照目录内的 manifest.json。
// 只用标准库，方便用户自己查看与手工恢复。
type Manifest struct {
	Layout    string    `json:"layout,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Source    string    `json:"source"`
	Files     []File    `json:"files"`
}

// File 是快照内单个文件的记录。
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
}

// Guard 绑定一个 data 目录与其备份根目录。
type Guard struct {
	// DataDir 是被保护的目录（配置里 sqlite.path 的父目录）。
	DataDir string
	// BackupRoot 是快照存放的根目录。
	BackupRoot string
	// DBName 是主库文件名，例如 rf4server.db。
	DBName string
	// Keep 是保留份数，<=0 时用 DefaultKeep。
	Keep int
}

// New 构造 Guard。dataDir 为空或 dbName 为空时返回错误：宁可让调用方
// 明确跳过保护，也不要静默地「保护了空气」。
func New(dataDir, dbName, backupRoot string) (*Guard, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("data 目录为空")
	}
	if strings.TrimSpace(dbName) == "" {
		return nil, errors.New("主库文件名为空")
	}
	if strings.TrimSpace(backupRoot) == "" {
		backupRoot = filepath.Join(dataDir, "backups")
	}
	return &Guard{
		DataDir:    filepath.Clean(dataDir),
		BackupRoot: filepath.Clean(backupRoot),
		DBName:     filepath.Base(dbName),
		Keep:       DefaultKeep,
	}, nil
}

// DBPath 返回主库路径。
func (g *Guard) DBPath() string {
	return filepath.Join(g.DataDir, g.DBName)
}

// Sidecars 返回主库当前存在的旁路文件路径。
func (g *Guard) Sidecars() []string {
	out := make([]string, 0, len(sidecarSuffixes))
	for _, suffix := range sidecarSuffixes {
		path := g.DBPath() + suffix
		if _, err := os.Stat(path); err == nil {
			out = append(out, path)
		}
	}
	return out
}

// Inspect 报告 data 目录当前是否适合直接迁移。
// 它只做文件系统检查：主库存在与否、旁路文件是否残留。
type Status struct {
	DBExists   bool
	Sidecars   []string
	BackupRoot string
}

// Status 采集当前状态，供启动日志与面板展示。
func (g *Guard) Status() Status {
	st := Status{BackupRoot: g.BackupRoot}
	if _, err := os.Stat(g.DBPath()); err == nil {
		st.DBExists = true
	}
	st.Sidecars = g.Sidecars()
	return st
}

// Prepare 在调用 seed.exe 之前执行：若主库存在，把整份 data 目录（含旁路文件）
// 快照到 BackupRoot。返回 nil 快照表示没有主库（首次启动，无需备份）。
//
// 返回 error 时调用方**必须中止迁移**：这份快照是回滚的唯一依据，
// 快照没建起来还继续让 seed.exe 改写主库，等于「迁移失败可回滚」的承诺作废。
//
// 注意：Prepare 只备份，**不**清理 -wal/-shm。正常重启时 WAL 里可能还有
// 已提交但未合并的玩家进度，无条件删除会静默丢数据（实测：保留 WAL 有 6 行，
// 删掉后只剩 1 行）。旁路文件只在迁移确实因库损坏失败后才清理，见 RepairSidecars。
func (g *Guard) Prepare() (*Snapshot, error) {
	st := g.Status()
	if !st.DBExists {
		return nil, nil
	}
	snap, err := g.Backup()
	if err != nil {
		return nil, err
	}
	snap.HadSidecar = len(st.Sidecars) > 0
	return snap, nil
}

// RepairSidecars 删除主库的 -wal/-shm，用于「迁移已失败且错误指向库损坏」的场景。
//
// 典型原因：Windows 合并复制把旧版 .db 与新版 -wal 拼在一起，SQLite 报
// "database disk image is malformed"。此时旁路文件本身即是污染源，删掉后
// 主库可正常打开。返回是否真的删掉了东西。
//
// 调用前提：确认没有 rf4ss 进程正在写这个库（launcher 在拉起服务端之前）。
func (g *Guard) RepairSidecars() (bool, error) {
	paths := g.Sidecars()
	if len(paths) == 0 {
		return false, nil
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return false, fmt.Errorf("清理旁路文件 %s: %w", filepath.Base(path), err)
		}
	}
	return true, nil
}

// ClearSidecars 无条件删除旁路文件。仅供测试与显式修复工具使用；
// 迁移流程请用 RepairSidecars，避免丢掉 WAL 里的已提交数据。
func (g *Guard) ClearSidecars() error {
	_, err := g.RepairSidecars()
	return err
}

// IsCorruptionError 判断 seed 的报错是否指向「数据库镜像坏了」。
//
// 只有这类错误才值得清理旁路文件后重试；语义错误（例如缺表、字段不符）
// 清 WAL 也没用，反而多丢一次数据。
func IsCorruptionError(message string) bool {
	lower := strings.ToLower(message)
	for _, marker := range []string{
		"malformed",
		"disk image is malformed",
		"not a database",
		"file is encrypted",
		"database corruption",
		"corrupt",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// Backup 把 data 目录复制成一份带 manifest 的快照，并清理超出 Keep 的旧快照。
func (g *Guard) Backup() (*Snapshot, error) {
	if err := os.MkdirAll(g.BackupRoot, 0o755); err != nil {
		return nil, fmt.Errorf("创建备份目录: %w", err)
	}
	// 快照目录名用 UTC 时间戳，保证排序即时间序；同秒内重复时加序号。
	base := "data-" + time.Now().UTC().Format("20060102T150405Z")
	dir := filepath.Join(g.BackupRoot, base)
	for i := 1; ; i++ {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			break
		}
		dir = filepath.Join(g.BackupRoot, fmt.Sprintf("%s-%d", base, i))
		if i > 99 {
			return nil, errors.New("无法分配备份目录名")
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建快照目录: %w", err)
	}

	snap := &Snapshot{Dir: dir, CreatedAt: time.Now().UTC()}
	manifest := Manifest{CreatedAt: snap.CreatedAt, Source: g.DataDir}

	// 只备份 data 目录的直接文件与子目录，跳过备份根自身（避免自我递归）。
	if err := g.copyTree(g.DataDir, dir, g.BackupRoot, snap, &manifest); err != nil {
		// 快照不完整就整体删掉，绝不留下「看起来能回滚、实际缺文件」的备份。
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := writeManifest(dir, manifest); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	g.prune()
	return snap, nil
}

// copyTree 递归复制 src 到 dst，跳过 skip 目录树与快照目录自身。
func (g *Guard) copyTree(src, dst, skip string, snap *Snapshot, manifest *Manifest) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("读取 %s: %w", src, err)
	}
	// Only wrap snapshots that would collide with the root metadata. Use the
	// same directory listing for the decision and the copy, including on Windows.
	if src == g.DataDir {
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), manifestName) {
				manifest.Layout = payloadLayout
				dst = filepath.Join(dst, payloadLayout)
				if err := os.Mkdir(dst, 0o755); err != nil {
					return fmt.Errorf("创建快照数据目录: %w", err)
				}
				break
			}
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		if filepath.Clean(srcPath) == filepath.Clean(skip) {
			continue
		}
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return fmt.Errorf("创建 %s: %w", dstPath, err)
			}
			if err := g.copyTree(srcPath, dstPath, skip, snap, manifest); err != nil {
				return err
			}
			continue
		}
		size, sum, err := copyFile(srcPath, dstPath)
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(g.DataDir, srcPath)
		if relErr != nil {
			rel = entry.Name()
		}
		manifest.Files = append(manifest.Files, File{
			Name:   filepath.ToSlash(rel),
			Size:   size,
			SHA256: sum,
		})
		snap.Files++
		snap.Bytes += size
	}
	return nil
}

// copyFile 复制单个文件并返回大小与 SHA256。
func copyFile(src, dst string) (int64, string, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, "", fmt.Errorf("打开 %s: %w", filepath.Base(src), err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, "", fmt.Errorf("创建 %s: %w", filepath.Base(dst), err)
	}
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(out, hash), in)
	closeErr := out.Close()
	if copyErr != nil {
		return 0, "", fmt.Errorf("复制 %s: %w", filepath.Base(src), copyErr)
	}
	if closeErr != nil {
		return 0, "", fmt.Errorf("关闭 %s: %w", filepath.Base(dst), closeErr)
	}
	return size, hex.EncodeToString(hash.Sum(nil)), nil
}

func writeManifest(dir string, manifest Manifest) error {
	data, err := marshalManifest(manifest)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, manifestName)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("写 manifest: %w", err)
	}
	return nil
}

// prune 只保留最近 Keep 份快照。
func (g *Guard) prune() {
	keep := g.Keep
	if keep <= 0 {
		keep = DefaultKeep
	}
	entries, err := os.ReadDir(g.BackupRoot)
	if err != nil {
		return
	}
	dirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "data-") {
			continue
		}
		dirs = append(dirs, entry.Name())
	}
	sort.Strings(dirs)
	for len(dirs) > keep {
		_ = os.RemoveAll(filepath.Join(g.BackupRoot, dirs[0]))
		dirs = dirs[1:]
	}
}

// Restore 用快照整体替换 data 目录内容，用于迁移失败后的回滚。
//
// 只覆盖快照里有的文件并清掉主库旁路文件；快照外的用户文件不删除，
// 避免把用户另外放进去的东西（例如自建的说明文件）一并抹掉。
func (g *Guard) Restore(snap *Snapshot) error {
	return g.restore(snap, false)
}

// RestoreExact removes files introduced after the snapshot before restoring it.
// Use this when replacing a data directory where preserving extra files would
// leave part of the attempted import behind.
func (g *Guard) RestoreExact(snap *Snapshot) error {
	return g.restore(snap, true)
}

func (g *Guard) restore(snap *Snapshot, exact bool) error {
	// Resolve and check the snapshot before removing live files or sidecars.
	source, err := snap.restoreSource()
	if err != nil {
		return err
	}
	if exact {
		if err := g.clearCurrentData("清理当前 data 文件"); err != nil {
			return err
		}
	}
	if err := g.ClearSidecars(); err != nil {
		return err
	}
	return g.restoreTree(source, g.DataDir, source == snap.Dir)
}

func (g *Guard) clearCurrentData(removeContext string) error {
	entries, err := os.ReadDir(g.DataDir)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("读取当前 data 目录: %w", err)
	}
	for _, entry := range entries {
		path := filepath.Join(g.DataDir, entry.Name())
		if filepath.Clean(path) == filepath.Clean(g.BackupRoot) {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("%s %s: %w", removeContext, entry.Name(), err)
		}
	}
	return nil
}

// ImportFrom 用另一份发布目录的 data 内容替换当前 data。
// 调用方必须先通过 Prepare 或 Backup 建立可回滚快照；backups 目录永远保留在目标目录。
func (g *Guard) ImportFrom(source string) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return fmt.Errorf("解析旧版本 data 目录: %w", err)
	}
	target, err := filepath.Abs(g.DataDir)
	if err != nil {
		return fmt.Errorf("解析当前 data 目录: %w", err)
	}
	if pathContains(target, source) || pathContains(source, target) {
		return errors.New("源存档目录不能与当前 data 目录重叠")
	}
	if st, err := os.Stat(filepath.Join(source, g.DBName)); err != nil || st.IsDir() {
		return fmt.Errorf("旧版本目录没有 %s", filepath.Join("data", g.DBName))
	}
	if err := g.clearCurrentData("清理当前存档"); err != nil {
		return err
	}
	if err := os.MkdirAll(g.DataDir, 0o755); err != nil {
		return fmt.Errorf("创建当前 data 目录: %w", err)
	}
	return copyImportTree(source, g.DataDir, filepath.Clean(filepath.Join(source, "backups")))
}

func pathContains(parent, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	if err != nil {
		return true
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func copyImportTree(src, dst, skip string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		if filepath.Clean(srcPath) == filepath.Clean(skip) {
			continue
		}
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return err
			}
			if err := copyImportTree(srcPath, dstPath, skip); err != nil {
				return err
			}
			continue
		}
		if _, _, err := copyFile(srcPath, dstPath); err != nil {
			return err
		}
	}
	return nil
}

func (g *Guard) restoreTree(src, dst string, skipMetadata bool) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("读取快照 %s: %w", src, err)
	}
	for _, entry := range entries {
		// 只有平铺快照根目录的清单是元数据。
		if skipMetadata && entry.Name() == manifestName {
			continue
		}
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return fmt.Errorf("创建 %s: %w", dstPath, err)
			}
			if err := g.restoreTree(srcPath, dstPath, false); err != nil {
				return err
			}
			continue
		}
		if _, _, err := copyFile(srcPath, dstPath); err != nil {
			return err
		}
	}
	return nil
}

// List 返回现有快照目录名（按时间升序），供面板展示。
func (g *Guard) List() ([]string, error) {
	entries, err := os.ReadDir(g.BackupRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	dirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "data-") {
			dirs = append(dirs, entry.Name())
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}
