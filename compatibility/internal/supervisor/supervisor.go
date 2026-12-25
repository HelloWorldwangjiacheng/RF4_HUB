// Package supervisor —— 子进程监督：按序启动、健康等待、环形日志、退避重启、启停 API。
//
// launcher（托盘/Web 面板）与命令行场景共用。子进程以同目录下的可执行文件
// 启动，stdout/stderr 经管道转发进环形缓冲（面板增量拉取）并同时落盘
// logs/<name>.log。任一进程意外退出按指数退避自动重启；显式 Stop 不重启。
package supervisor

import (
	"bufio"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/logging"
)

// ProcState 进程状态。
type ProcState string

const (
	StateStopped  ProcState = "stopped"
	StateStarting ProcState = "starting"
	StateRunning  ProcState = "running"
	StateBackoff  ProcState = "backoff" // 意外退出，等待重启
	StateFailed   ProcState = "failed"  // 连续失败放弃
)

const (
	maxBackoff     = 30 * time.Second
	healthWait     = 20 * time.Second
	maxConsecFails = 5
)

// ErrUnknownProcess 未知进程名。StartOne/StopOne/RestartOne 都用它包一层返回，
// 调用方（HTTP 路由）据此回 4xx，而不是把用户输入错误当成服务端故障回 500。
var ErrUnknownProcess = errors.New("未知进程")

// Spec 一个受管进程的定义。
type Spec struct {
	Name     string // gameserver / gateway
	ExeName  string // 可执行文件名（相对 launcher 同目录）
	Args     []string
	ObsPort  string // 观测端口（":9502" 形式；健康检查用，空=不检查）
	LogFile  string
	Critical bool // true：该进程退出则全组停机
}

// BuildInfo 是子进程自报的构建身份。旧服务仅提供 rf4_build_info。
// 没跑起来或观测端口不通时为 nil——"读不到"必须与"版本是 dev"区分开。
type BuildInfo struct {
	Version       string `json:"version"`
	BuildTS       string `json:"buildts"`
	Commit        string `json:"commit"`
	Source        string `json:"source"`
	OverlayCommit string `json:"overlay_commit,omitempty"`
	OverlayAPI    string `json:"overlay_api,omitempty"`
}

// ProcInfo 面板展示的进程快照。
type ProcInfo struct {
	Name     string    `json:"name"`
	State    ProcState `json:"state"`
	PID      int       `json:"pid"`
	Restarts int       `json:"restarts"`
	UptimeS  float64   `json:"uptime_s"`
	// RunningBuild 是进程内存里真正在跑的构建；仅 StateRunning 时对外暴露。
	// nil = 还没起来、端口不通、或进程已停止/失败/退避（停了就不能再叫 running）。
	RunningBuild *BuildInfo `json:"running_build,omitempty"`
	// ExeChanged 为真表示磁盘上的可执行文件已被替换，与正在跑的这份不同
	// （重启后才会生效）。不比对的话，面板只显示 launcher 自己的版本，
	// 看不出子进程已经换了人。
	ExeChanged bool `json:"exe_changed"`
	// LogFile 是日志落盘路径（未配置落盘时为空）；LogError 是最近一次
	// 落盘失败原因。两者都进 /api/status，让"日志没写"能被直接看见。
	LogFile  string `json:"log_file,omitempty"`
	LogError string `json:"log_error,omitempty"`
	// RotateError 是最近一次日志轮转改名失败的原因（例如别的程序正开着旧文件）。
	// 那种情况日志照写不误，只是历史份没让走、文件会涨过上限，得让运维看得见。
	RotateError string `json:"rotate_error,omitempty"`
}

type proc struct {
	spec       Spec
	cmd        *exec.Cmd
	stdoutDone chan struct{} // stdout/stderr 管道读完后关闭；由 s.mu 保护
	state      ProcState
	pid        int
	startedAt  time.Time
	restarts   int
	fails      int

	ringMu  sync.Mutex
	ring    []string // 环形日志（含时间戳前缀）
	ringSeq int64    // 已写入总行数（增量拉取游标）

	stopReq bool // 用户显式停止
	// logFile 由 ringMu 保护：logf 每次写入都持该锁，Stop/重启时关闭同一把锁。
	// 落盘失败时置 logErr 并继续只写环形缓冲——面板仍可用，但 /api/status
	// 会把原因报出来，不再静默丢日志。
	logFile *logging.File
	logErr  string

	// exeSize/exeMod 是 launch 时刻可执行文件的指纹。磁盘上的文件
	// 之后被替换（另一个构建覆盖 bin/），两者就不再相等——重启前
	// 跑的还是旧代码，这个状态从外部看不见。
	exeSize int64
	exeMod  time.Time

	// 与进程状态一起由 s.mu 保护，观测请求在锁外执行。
	build     *BuildInfo
	buildRead time.Time
}

// Supervisor 全组监督器。
type Supervisor struct {
	mu       sync.Mutex
	dir      string   // 可执行文件所在目录
	workDir  string   // 子进程工作目录（空=继承当前进程工作目录）
	extraEnv []string // 附加环境变量（KEY=VALUE）
	config   string   // 传给子进程的 -config 值
	procs    map[string]*proc
	order    []string // 启动顺序
	stopping bool
	logDir   string
	onState  func() // 状态变化回调（托盘图标刷新），可为 nil

	lgMu    sync.Mutex
	lg      []string // launcher 级进度日志（StartAll 每步）
	lgSeq   int64
	lgFile  *logging.File // launcher 级进度落盘（logDir 为空时为 nil）
	lgTried bool          // 只尝试打开 launcher.log 一次，失败不反复重建
	LastErr string        // StartAll/StartOne 的最近错误（面板展示）
	// LastFail 是最近一次失败的结构化描述。
	//
	// 为什么不能只留 LastErr 字符串：LastErr 里混着 Go 的原始错误
	// （"dial tcp 127.0.0.1:9501: connectex: ... refused"），面板只能原样贴出来。
	// 中文页面看到英文系统错误、英文页面看到中文进程名，两边都不合格。
	// 把「哪个进程 / 哪个端口 / 哪一类失败」拆成字段，由面板按语言渲染。
	LastFail *Failure `json:"last_failure,omitempty"`
}

// Failure 是一次启动失败的结构化描述。
//
// Kind 是有限枚举，面板按它选文案；Detail 是给懂行的人看的原始错误，
// 任何语言下都原样保留（它来自操作系统，翻译只会失真）。
type Failure struct {
	Kind    string `json:"kind"`              // timeout | launch | missing_exe | bind | unknown
	Process string `json:"process,omitempty"` // gameserver / gateway / admin
	Port    int    `json:"port,omitempty"`    // 相关端口（健康检查失败时）
	Addr    string `json:"addr,omitempty"`    // 相关监听地址
	Detail  string `json:"detail,omitempty"`  // 原始错误正文
}

// Kind 取值。面板按这些值查文案表，新增一种必须同时补四门语言的译文。
const (
	FailTimeout    = "timeout"
	FailLaunch     = "launch"
	FailMissingExe = "missing_exe"
	FailUnknown    = "unknown"
)

// String 让 Failure 能直接当 error 用，同时保留原始错误给日志。
func (f *Failure) String() string {
	if f == nil {
		return ""
	}
	who := f.Process
	if who == "" {
		who = "服务"
	}
	switch f.Kind {
	case FailTimeout:
		return fmt.Sprintf("%s 健康检查超时（端口 %d 无响应）", who, f.Port)
	case FailMissingExe:
		return fmt.Sprintf("%s 找不到可执行文件：%s", who, f.Detail)
	case FailLaunch:
		return fmt.Sprintf("%s 启动失败：%s", who, f.Detail)
	default:
		return f.Detail
	}
}

// New 构建监督器。binDir 为子进程可执行目录；configPath 透传 -config；
// logDir 为日志落盘目录（空=不落盘）。
func New(binDir, configPath, logDir string) *Supervisor {
	s := &Supervisor{
		dir:    binDir,
		config: configPath,
		procs:  map[string]*proc{},
		logDir: logDir,
	}
	// 启动顺序即依赖顺序：gameserver（隧道服务端）→ gateway（接入）→ admin。
	// 三个进程均由 rf4ss 发布包提供，offline launcher 不链接服务端源码。
	for _, sp := range []Spec{
		{Name: "gameserver", ExeName: "gameserver.exe", ObsPort: "9502", LogFile: "gameserver.log"},
		{Name: "gateway", ExeName: "gateway.exe", ObsPort: "9501", LogFile: "gateway.log"},
		{Name: "admin", ExeName: "admin.exe", ObsPort: "9503", LogFile: "admin.log"},
	} {
		sp.Args = []string{"-config", configPath}
		p := &proc{spec: sp, state: StateStopped}
		s.procs[sp.Name] = p
		s.order = append(s.order, sp.Name)
	}
	return s
}

// SetObsAddrs 用配置里的观测地址覆盖内置默认端口。
//
// 健康检查与构建身份都打观测端口，之前写死 9501/9502/9503：
// 配置里换成别的端口（例如为避免和已运行实例端口冲突而整体平移）时，
// 进程明明起来了却会被判成「健康检查超时」，面板的端口快照也会与
// 实际监听不一致——因为那一份是从配置读的。空串表示沿用默认值。
func (s *Supervisor) SetObsAddrs(gateway, game, admin string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, addr := range map[string]string{
		"gateway":    gateway,
		"gameserver": game,
		"admin":      admin,
	} {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			continue
		}
		if p := s.procs[name]; p != nil {
			p.spec.ObsPort = addr
		}
	}
}

// SetWorkDir sets the working directory for child processes (RunOnce and launch).
// When empty, child processes inherit the current process working directory.
func (s *Supervisor) SetWorkDir(dir string) {
	s.mu.Lock()
	s.workDir = dir
	s.mu.Unlock()
}

// SetEnv sets additional environment variables (KEY=VALUE) passed to child processes
// started by RunOnce and launch.
func (s *Supervisor) SetEnv(env []string) {
	var copied []string
	if len(env) > 0 {
		copied = append([]string(nil), env...)
	}
	s.mu.Lock()
	s.extraEnv = copied
	s.mu.Unlock()
}

// RunOnce 运行同目录下的一次性服务端工具（当前用于 seed.exe），返回合并输出。
// 工具进程不进入监督组，不会在退出后自动重启。
func (s *Supervisor) RunOnce(name string, args ...string) ([]byte, error) {
	exe := filepath.Join(s.dir, name)
	if _, err := os.Stat(exe); err != nil {
		return nil, fmt.Errorf("找不到 %s（请确认服务端发布包已解压到 launcher 同目录）", name)
	}
	s.mu.Lock()
	workDir := s.workDir
	extraEnv := append([]string(nil), s.extraEnv...)
	s.mu.Unlock()
	cmd := exec.Command(exe, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.SysProcAttr = childSysProcAttr()
	return cmd.CombinedOutput()
}

// SetStateCallback 注册状态变化回调（托盘图标刷新）。
func (s *Supervisor) SetStateCallback(f func()) { s.onState = f }

func (s *Supervisor) notify() {
	if s.onState != nil {
		s.onState()
	}
}

// StartAll 按序启动全部进程（每个等到健康或超时）。
func (s *Supervisor) StartAll() error {
	s.mu.Lock()
	s.stopping = false
	s.mu.Unlock()
	for _, name := range s.order {
		s.slogf("启动 %s …", name)
		if err := s.StartOne(name); err != nil {
			kind := FailLaunch
			if errors.Is(err, os.ErrNotExist) {
				kind = FailMissingExe
			}
			s.recordFailure(&Failure{Kind: kind, Process: name, Detail: err.Error()})
			s.slogf("启动 %s 失败: %v", name, err)
			return fmt.Errorf("%s: %w", name, err)
		}
		p := s.procs[name]
		if p.spec.ObsPort != "" {
			if err := waitHealthy(p.spec.ObsPort, healthWait); err != nil {
				port := obsPortNumber(p.spec.ObsPort)
				s.recordFailure(&Failure{Kind: FailTimeout, Process: name, Port: port, Detail: err.Error()})
				s.slogf("%s 健康检查超时: %v", name, err)
				return fmt.Errorf("%s 健康检查超时: %w", name, err)
			}
		}
		s.slogf("%s 就绪", name)
	}
	s.clearFailure()
	s.slogf("全部进程就绪")
	go s.RefreshBuilds() // 首次启动不必等到下一次定时刷新，查询不阻塞就绪。
	return nil
}

// recordFailure 记下结构化失败，并同步维护 LastErr 供老调用方使用。
func (s *Supervisor) recordFailure(f *Failure) {
	s.mu.Lock()
	s.LastFail = f
	s.LastErr = f.String()
	s.mu.Unlock()
}

func (s *Supervisor) clearFailure() {
	s.mu.Lock()
	s.LastFail = nil
	s.LastErr = ""
	s.mu.Unlock()
}

// LastFailure 返回最近一次失败的结构化描述（无失败时为 nil）。
func (s *Supervisor) LastFailure() *Failure {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.LastFail == nil {
		return nil
	}
	cp := *s.LastFail
	return &cp
}

// obsPortNumber 从观测口配置取端口号（"9502" / ":9502" 都认），读不出返回 0。
func obsPortNumber(obs string) int {
	obs = strings.TrimSpace(obs)
	if obs == "" {
		return 0
	}
	if i := strings.LastIndex(obs, ":"); i >= 0 {
		obs = obs[i+1:]
	}
	n := 0
	for _, r := range obs {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	if n <= 0 || n >= 65536 {
		return 0
	}
	return n
}

// StartOne 启动单个进程（进入监督循环）。
func (s *Supervisor) StartOne(name string) error {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return errors.New("正在停止，拒绝启动")
	}
	p := s.procs[name]
	if p == nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrUnknownProcess, name)
	}
	if p.state == StateRunning || p.state == StateStarting {
		s.mu.Unlock()
		return nil // 已在运行
	}
	p.stopReq = false
	p.state = StateStarting
	s.mu.Unlock()

	if err := s.launch(p); err != nil {
		s.mu.Lock() // state 由 s.mu 保护，Status 会在锁内读
		p.state = StateFailed
		s.mu.Unlock()
		s.slogf("launch %s 失败: %v", name, err)
		s.notify()
		return err
	}
	go s.supervise(p)
	s.notify()
	return nil
}

// launch 实际拉起子进程（日志管道 + 落盘）。
func (s *Supervisor) launch(p *proc) error {
	exe := filepath.Join(s.dir, p.spec.ExeName)
	fi, err := os.Stat(exe)
	if err != nil {
		return fmt.Errorf("找不到 %s（请确认与 launcher 同目录）: %w", p.spec.ExeName, err)
	}
	s.openLogFile(p)
	s.mu.Lock()
	workDir := s.workDir
	extraEnv := append([]string(nil), s.extraEnv...)
	s.mu.Unlock()
	cmd := exec.Command(exe, p.spec.Args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.SysProcAttr = childSysProcAttr() // Windows: 隐藏子进程控制台黑框
	// 子进程工作目录与 launcher 相同，使 config、server_data、data 等
	// 相对路径保持一致；launcher 启动时已切换到仓库根目录。
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout // 合并 stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	// StdoutPipe 由 Wait 关闭，所以必须先等扫描器读到 EOF 再 Wait；
	// 否则进程最后几行可能还没被 scanner 取走就被管道关闭丢掉。
	stdoutDone := make(chan struct{})
	// 这些字段都由 s.mu 保护（Status/supervise/StopOne 都持锁读写），
	// 新进程刚起来时的第一次 Status 快照必须拿到完整一致的一组值。
	s.mu.Lock()
	p.cmd = cmd
	p.stdoutDone = stdoutDone
	p.pid = cmd.Process.Pid
	p.state = StateRunning
	p.startedAt = time.Now()
	p.exeSize = fi.Size()
	p.exeMod = fi.ModTime()
	s.clearBuild(p) // 新进程，旧的身份作废
	s.mu.Unlock()
	p.logf("[%s] 已启动 pid=%d", p.spec.Name, p.pid)

	go func() {
		defer close(stdoutDone)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			p.logf("%s", sc.Text())
		}
	}()
	return nil
}

// supervise 监督循环：等待退出；意外退出按退避重启。
func (s *Supervisor) supervise(p *proc) {
	stopIfRequested := func() bool {
		s.mu.Lock()
		stopping := s.stopping || p.stopReq
		s.mu.Unlock()
		if !stopping {
			return false
		}
		// 最终行和管道尾行都写完后再关句柄；状态也等落盘后才置 stopped，
		// 这样 StopAll 不会提前返回并让 Close 抢先关掉文件。
		p.logf("[%s] 已停止", p.spec.Name)
		p.closeLogFile()
		s.mu.Lock()
		p.state = StateStopped
		p.pid = 0
		s.clearBuild(p)
		s.mu.Unlock()
		s.notify()
		return true
	}

	backoff := time.Second
	for {
		s.mu.Lock()
		cmd, stdoutDone := p.cmd, p.stdoutDone
		s.mu.Unlock()
		if cmd == nil {
			return
		}
		// Wait 会关掉 StdoutPipe，先等 scanner 读完才能保住最后几行输出。
		if stdoutDone != nil {
			<-stdoutDone
		}
		err := cmd.Wait()

		if stopIfRequested() {
			return
		}
		s.mu.Lock()
		p.fails++
		p.restarts++
		consec := p.fails
		if consec > maxConsecFails {
			p.state = StateFailed
			s.clearBuild(p)
			s.mu.Unlock()
			p.logf("[%s] 意外退出（%v）；连续失败超过 %d 次，放弃重启",
				p.spec.Name, err, maxConsecFails)
			s.notify()
			return
		}
		p.state = StateBackoff
		s.clearBuild(p)
		s.mu.Unlock()
		p.logf("[%s] 意外退出（%v），第 %d 次重启（连续失败 %d）",
			p.spec.Name, err, p.restarts, consec)
		s.notify()

		time.Sleep(backoff)
		backoff = min(backoff*2, maxBackoff)

		if stopIfRequested() {
			return
		}
		if err := s.launch(p); err != nil {
			p.logf("[%s] 重启失败: %v", p.spec.Name, err)
			continue
		}
		s.mu.Lock()
		p.fails = 0 // 拉起成功清零连续失败
		s.mu.Unlock()
		s.notify()
	}
}

// StopOne 停止单个进程（显式停止，不自动重启）。未知进程名返回错误，
// 与 StartOne/RestartOne 行为一致，调用方可据此回错误而不是静默成功。
func (s *Supervisor) StopOne(name string) error {
	s.mu.Lock()
	p := s.procs[name]
	if p == nil {
		s.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrUnknownProcess, name)
	}
	p.stopReq = true
	s.clearBuild(p) // 停止指令已下达，不再对外报旧身份
	cmd := p.cmd
	s.mu.Unlock()
	s.slogf("停止 %s …", name)
	if cmd != nil && cmd.Process != nil {
		p.logf("[%s] 收到停止指令", name)
		_ = cmd.Process.Kill() // SQLite WAL 下安全；硬杀避免 Windows 信号复杂性
	}
	// 这里不关句柄：supervise 在 cmd.Wait 后还要写“已停止”并接收管道尾行，
	// 句柄在那里关闭，保证生命周期日志完整落盘。
	return nil
}

// StopAll 停止全部（退出用）。
func (s *Supervisor) StopAll() {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	for _, name := range s.order {
		_ = s.StopOne(name)
	}
	// 等待全部落定（最多 10s）
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		busy := false
		s.mu.Lock()
		for _, p := range s.procs {
			if p.state == StateRunning || p.state == StateStarting || p.state == StateBackoff {
				busy = true
			}
		}
		s.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// RestartOne 重启单个进程。未知进程名返回错误，不 panic。
func (s *Supervisor) RestartOne(name string) error {
	s.slogf("重启 %s …", name)
	if err := s.StopOne(name); err != nil { // 未知进程名在这里就返回，不进等待循环
		return err
	}
	// 等待停止落定。状态只经 procState 在 s.mu 下读：锁外直接解引用
	// s.procs[name].state 既会对未知名字 nil 解引用，也与 supervise 的状态写入竞争。
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if s.procState(name) == StateStopped {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return s.StartOne(name)
}

// procState 在 s.mu 下读进程状态。p.state 由 s.mu 保护，锁外直接读会与
// supervise/StopOne/launch 的状态写入构成数据竞争；未知进程名返回空串。
func (s *Supervisor) procState(name string) ProcState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.procs[name]; p != nil {
		return p.state
	}
	return ""
}

// LastError StartAll 最近错误（空=无）。
func (s *Supervisor) LastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LastErr
}

// Dir 返回服务端可执行文件所在目录。
//
// 面板要用它区分「本发布包的服务端进程」与「别的程序」：launcher 重启后不会接管
// 上次遗留的子进程，但那些进程仍占着端口，只按 PID 判会被误报成外部冲突。
func (s *Supervisor) Dir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dir
}

// Status 全组快照。
func (s *Supervisor) Status() []ProcInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ProcInfo, 0, len(s.order))
	for _, name := range s.order {
		p := s.procs[name]
		uptime := 0.0
		if p.state == StateRunning && !p.startedAt.IsZero() {
			uptime = time.Since(p.startedAt).Seconds()
		}
		// 只有真正在跑的进程才配叫 running_build：停掉/退避/失败后，
		// 即使缓存里还留着上一次自报的身份，也不能再对外暴露，
		// 否则面板会在进程停止后继续显示旧版本（且端口可能已被复用）。
		var bi *BuildInfo
		if p.state == StateRunning && p.build != nil {
			cp := *p.build
			bi = &cp
		}
		p.ringMu.Lock()
		logErr := p.logErr
		rotateErr := ""
		if p.logFile != nil {
			if err := p.logFile.RotateError(); err != nil {
				rotateErr = err.Error()
			}
		}
		p.ringMu.Unlock()
		out = append(out, ProcInfo{
			Name: name, State: p.state, PID: p.pid,
			Restarts: p.restarts, UptimeS: uptime,
			RunningBuild: bi,
			ExeChanged:   s.exeChanged(p),
			LogFile:      s.LogFilePath(name),
			LogError:     logErr,
			RotateError:  rotateErr,
		})
	}
	return out
}

// exeChanged 磁盘上的可执行文件是否已不同于启动这份进程时的文件。
//
// 覆盖 bin/ 不会影响正在跑的进程（Windows 允许替换运行中可执行文件的目录项），
// 但重启就会换人。若不比对，唯一的变化是下次重启后日志里多一行 version，
// 没有任何「你部署的那份已经不在了」的提示。
func (s *Supervisor) exeChanged(p *proc) bool {
	if p.exeSize == 0 || p.state != StateRunning {
		return false
	}
	fi, err := os.Stat(filepath.Join(s.dir, p.spec.ExeName))
	if err != nil {
		return false
	}
	return fi.Size() != p.exeSize || !fi.ModTime().Equal(p.exeMod)
}

// AllRunning 全部处于 running。
func (s *Supervisor) AllRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.procs {
		if p.state != StateRunning {
			return false
		}
	}
	return true
}

// waitHealthy 轮询观测端口 /healthz。
func waitHealthy(obsPort string, timeout time.Duration) error {
	addr := normalizeObs(obsPort)
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + addr + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("%s: %v", addr, lastErr)
}

// normalizeObs "9502"/":9502"/"host:port" → "127.0.0.1:9502"/原样。
func normalizeObs(addr string) string {
	if !strings.Contains(addr, ":") {
		return "127.0.0.1:" + addr
	}
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	return addr
}
