package supervisor

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/logging"
)

const ringLines = 800 // 每进程内存日志行数

// slogf 记 launcher 级进度（/api/logs?name=_launcher 增量拉取）。
func (s *Supervisor) slogf(format string, a ...any) {
	line := time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, a...)
	s.lgMu.Lock()
	s.lg = append(s.lg, line)
	if len(s.lg) > ringLines {
		s.lg = s.lg[len(s.lg)-ringLines:]
	}
	s.lgSeq++
	s.appendLauncherLineLocked(line)
	s.lgMu.Unlock()
}

// SetLauncherLog 注入 launcher 级日志的落盘句柄（由调用方打开）。
//
// launcher 自身也会写同一份日志，让两边共用一个句柄可以避免同一文件被两个
// 句柄交错追加。注入后 Close 仍会关闭它，调用方重复关闭是安全的。
func (s *Supervisor) SetLauncherLog(f *logging.File) {
	s.lgMu.Lock()
	s.lgFile = f
	// 注入失败（nil）时保持"没试过"，让 ensureLauncherLog 后续还有机会重开。
	s.lgTried = f != nil
	s.lgMu.Unlock()
}

// appendLauncherLineLocked 落盘一行 launcher 日志（调用方持 lgMu）。
func (s *Supervisor) appendLauncherLineLocked(line string) {
	s.ensureLauncherLog()
	if s.lgFile != nil {
		_ = s.lgFile.WriteLine(line)
	}
}

// ensureLauncherLog 首次写 launcher 级日志时打开 logs/launcher.log（调用方持 lgMu）。
//
// launcher 以 -H=windowsgui 构建，没有控制台，任何 fmt.Println 都会被丢弃。
// 不落盘的话，"启动失败""hosts 切换失败"这类只有 launcher 才知道的事件
// 在机器上不留任何痕迹。
func (s *Supervisor) ensureLauncherLog() {
	if s.lgTried || s.logDir == "" {
		return
	}
	s.lgTried = true
	f, err := logging.OpenFile(filepath.Join(s.logDir, "launcher.log"))
	if err != nil {
		s.lg = append(s.lg, time.Now().Format("15:04:05")+" launcher 日志落盘失败: "+err.Error())
		s.lgSeq++
		return
	}
	s.lgFile = f
}

func (p *proc) logf(format string, a ...any) {
	line := time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, a...)
	p.ringMu.Lock()
	p.ring = append(p.ring, line)
	if len(p.ring) > ringLines {
		p.ring = p.ring[len(p.ring)-ringLines:]
	}
	p.ringSeq++
	if p.logFile != nil {
		if err := p.logFile.WriteLine(line); err != nil {
			p.logErr = err.Error()
		}
	}
	p.ringMu.Unlock()
}

// openLogFile 为进程打开（或复用）日志文件。
//
// 每次拉起都重新打开：先关闭上一次的句柄，失败时清空 logFile 供下次重试。
// 旧实现在首次打开失败后永不重试（p.logFile 始终为 nil 却被当成"已打开"），
// 重启也不重新打开，磁盘被占满或目录权限修好后仍然一条不写。
func (s *Supervisor) openLogFile(p *proc) {
	if s.logDir == "" {
		return
	}
	path := filepath.Join(s.logDir, p.spec.LogFile)

	p.ringMu.Lock()
	if p.logFile != nil {
		_ = p.logFile.Close()
		p.logFile = nil
	}
	p.ringMu.Unlock()

	f, err := logging.OpenFile(path)
	if err != nil {
		p.ringMu.Lock()
		p.logErr = err.Error()
		p.ringMu.Unlock()
		s.slogf("日志落盘失败（%s）: %v；仅保留面板日志", path, err)
		return
	}
	p.ringMu.Lock()
	p.logFile = f
	p.logErr = ""
	p.ringMu.Unlock()
}

// closeLogFile 关闭进程日志句柄（停机/退出时调用，让文件能被外部工具安全读取）。
func (p *proc) closeLogFile() {
	p.ringMu.Lock()
	if p.logFile != nil {
		_ = p.logFile.Close()
		p.logFile = nil
	}
	p.ringMu.Unlock()
}

// LogFilePath 返回进程日志文件的绝对路径（未配置落盘时为空）。
func (s *Supervisor) LogFilePath(name string) string {
	if s.logDir == "" {
		return ""
	}
	p := s.procs[name]
	if p == nil {
		return ""
	}
	abs, err := filepath.Abs(filepath.Join(s.logDir, p.spec.LogFile))
	if err != nil {
		return filepath.Join(s.logDir, p.spec.LogFile)
	}
	return abs
}

// Close 关闭全部日志句柄（launcher 退出前调用）。进程仍在跑时句柄会被丢弃，
// 因此只在 StopAll 之后使用。
func (s *Supervisor) Close() {
	for _, name := range s.order {
		if p := s.procs[name]; p != nil {
			p.closeLogFile()
		}
	}
	s.lgMu.Lock()
	if s.lgFile != nil {
		_ = s.lgFile.Close()
		s.lgFile = nil
	}
	s.lgMu.Unlock()
}

// LauncherLogPath 返回 launcher 级日志文件路径（未配置落盘时为空）。
func (s *Supervisor) LauncherLogPath() string {
	if s.logDir == "" {
		return ""
	}
	abs, err := filepath.Abs(filepath.Join(s.logDir, "launcher.log"))
	if err != nil {
		return filepath.Join(s.logDir, "launcher.log")
	}
	return abs
}

// Logs 增量取环形日志：since 为上次游标（0=从头取现有全部）。
// name="_launcher" 返回 launcher 级进度日志。
func (s *Supervisor) Logs(name string, since int64) ([]string, int64) {
	if name == "_launcher" {
		s.lgMu.Lock()
		defer s.lgMu.Unlock()
		start := int64(len(s.lg)) - (s.lgSeq - since)
		if start < 0 {
			start = 0
		}
		if start > int64(len(s.lg)) {
			start = int64(len(s.lg))
		}
		out := make([]string, int64(len(s.lg))-start)
		copy(out, s.lg[start:])
		return out, s.lgSeq
	}
	s.mu.Lock()
	p := s.procs[name]
	s.mu.Unlock()
	if p == nil {
		return nil, 0
	}
	p.ringMu.Lock()
	defer p.ringMu.Unlock()
	start := int64(len(p.ring)) - (p.ringSeq - since)
	if start < 0 {
		start = 0
	}
	if start > int64(len(p.ring)) {
		start = int64(len(p.ring))
	}
	out := make([]string, int64(len(p.ring))-start)
	copy(out, p.ring[start:])
	return out, p.ringSeq
}
