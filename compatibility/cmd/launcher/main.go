// launcher owns the client-facing desktop experience. The rf4ss server
// processes and their database remain in the server repository; this program
// only supervises the released binaries, proxies the admin UI and launches RF4.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/getlantern/systray"

	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/buildinfo"
	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/dataguard"
	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/launchercfg"
	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/logging"
	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/portscan"
	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/supervisor"
	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/updatecheck"
)

//go:embed panel.html
var panelHTML []byte

type app struct {
	cfg      *launchercfg.Config
	cfgPath  string
	sup      *supervisor.Supervisor
	log      logger
	panelURL string
	admin    http.Handler

	ctx             context.Context
	cancel          context.CancelFunc
	externalManaged bool
	// hubManaged marks the embedded compatibility process started by RF4 Hub.
	// It keeps the tray surface recognizable without changing the standalone
	// package behavior.
	hubManaged bool

	runErrMu sync.RWMutex
	runErr   string

	gameMu    sync.RWMutex
	startGame func(*exec.Cmd) error

	updates *updatecheck.Checker

	updateHealthMu    sync.RWMutex
	updateHealthState updateHealth

	trayMu    sync.Mutex
	trayReady bool
	trayColor int
	trayTip   string

	// portStatesFn 是端口快照的注入点，仅测试使用（nil = 走真实的 portscan.Scan）。
	// 「有外部服务端在跑时不迁移/不回滚」这条保护唯一的输入就是端口快照，
	// 单测里没法真的拉起一组 gateway/gameserver，只能从这个接缝喂。
	portStatesFn func() []portscan.State

	// migrationSkipped 记录「本次进程内仍有未完成的迁移」。
	//
	// 广义覆盖所有迁移没成功的原因：外部服务端独占、备份失败、seed.exe 最终失败。
	// 它只为一件事存在：任何 start/restart 入口都必须先看它。
	// 为 true → schema 可能还没升级，必须先跑 prepareServer()；
	// 为 false → 说明迁移成功过，直接 StartAll() 即可，不重复备份。
	// 这样既不会让用户在迁移失败后绕过保护直接启动，也不会在正常重启时浪费快照配额。
	migrationMu      sync.Mutex
	migrationSkipped bool
	migrationState   string

	// migrateMu 保证同一时刻只有一个 prepareServer() 在跑。
	// 冷启动迁移进入 prepareServerLocked 后，HTTP handler / 托盘 goroutine
	// 的 ensureMigrationReady() 可能并发进来：migrationSkipped 此时还是 false
	// （prepareServer 还没走到失败分支），没有这把锁它们会直接 StartAll，
	// 完全绕过正在执行的迁移。
	migrateMu sync.Mutex

	saveMigrationListenersFn func() (map[int][]portscan.Occupant, error)
	restoreSaveMigrationFn   func(*dataguard.Guard, *dataguard.Snapshot) error
}

type logger interface {
	Info(string)
	Warn(string)
	Error(string)
}

func main() {
	configPath := flag.String("config", "config.yaml", "配置文件路径")
	panelAddr := flag.String("panel-addr", "127.0.0.1:9500", "控制面板监听地址（仅本机）")
	binDirFlag := flag.String("bin-dir", "", "服务端可执行文件目录（留空则使用 launcher 同目录）")
	noAutostart := flag.Bool("no-autostart", false, "启动时不自动拉起服务端进程（由外部管理器托管时使用）")
	noBrowser := flag.Bool("no-browser", false, "启动时不自动打开浏览器面板")
	hubManaged := flag.Bool("hub-managed", false, "由 RF4 Hub 管理，关闭独立更新检查")
	flag.Parse()

	if workDir := resolveWorkDir(*configPath); workDir != "" {
		if err := os.Chdir(workDir); err != nil {
			showFatal("切换工作目录失败", err)
			return
		}
	}
	cfg, err := launchercfg.Load(*configPath)
	if err != nil {
		showFatal("配置加载失败", err)
		return
	}
	launcherLog, logErr := logging.OpenFile(filepath.Join("logs", "launcher.log"))
	if logErr != nil {
		fmt.Println("launcher WARN: 日志落盘不可用:", logErr)
	}

	appCtx, appCancel := context.WithCancel(context.Background())
	a := &app{
		cfg: cfg, cfgPath: *configPath, log: panelLogger{f: launcherLog},
		ctx: appCtx, cancel: appCancel,
		externalManaged: *noAutostart,
		hubManaged:      *hubManaged || os.Getenv("RF4_HUB_MANAGED") == "1",
		trayColor:       3, trayTip: "RF4 本地服务控制中心",
		updates: updatecheck.New(updatecheck.DefaultSources, updateStateFile),
	}
	a.admin, err = newAdminProxy(cfg)
	if err != nil {
		showFatal("管理后台代理初始化失败", err)
		return
	}

	mux := http.NewServeMux()
	mux.Handle("/admin/", http.HandlerFunc(a.handleAdmin))
	mux.HandleFunc("/admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/api/admin/retry", a.handleAdminRetry)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		lang, fromQuery := panelLangFromRequest(r, w)
		if fromQuery {
			setPanelLangCookies(w, lang)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Vary", "Cookie, Accept-Language")
		_, _ = w.Write(renderPanel(panelHTML, lang))
	})
	mux.HandleFunc("/api/status", a.handleStatus)
	mux.HandleFunc("/api/overview", a.handleOverview)
	mux.HandleFunc("/api/logs", a.handleLogs)
	mux.HandleFunc("/api/start", a.actionHandler("start"))
	mux.HandleFunc("/api/stop", a.actionHandler("stop"))
	mux.HandleFunc("/api/restart", a.actionHandler("restart"))
	mux.HandleFunc("/api/game/config", a.handleGameConfig)
	mux.HandleFunc("/api/game/launch", a.handleGameLaunch)
	mux.HandleFunc("/api/hosts", a.handleHosts)
	mux.HandleFunc("/api/dataguard", a.handleDataGuard)
	mux.HandleFunc("/api/save-migrations", a.handleSaveMigrations)
	mux.HandleFunc("POST /api/dataguard/open", a.handleOpenBackupDir)
	mux.HandleFunc("POST /api/port/kill", a.handlePortKill)
	mux.HandleFunc("POST /api/update/dismiss", a.handleUpdateDismiss)
	mux.HandleFunc("/api/open-admin", func(w http.ResponseWriter, r *http.Request) {
		openBrowser(a.panelURL + "#admin")
		_ = r
		w.WriteHeader(http.StatusNoContent)
	})

	// 自动启动路径必须在 HTTP 请求入口开放前就持有迁移锁。
	// 否则 a.sup 初始化后到迁移 goroutine 真正开跑之间，/api/start 仍可能
	// 通过 ensureMigrationReady 的 TryLock 并抢先拉起服务端。
	if !*noAutostart {
		a.migrateMu.Lock()
	} else {
		// 外部托管时不在启动时迁移，首次由面板接管启动时再检查。
		a.setMigrationPending(true)
	}

	ln, err := net.Listen("tcp", *panelAddr)
	if err != nil {
		showFatal("控制面板监听失败", err)
		return
	}
	a.panelURL = "http://" + normalizeLocal(ln.Addr().String())
	go func() { _ = http.Serve(ln, a.panelHandler(mux)) }()
	// Hub is the only version manager, including standalone supervision.
	// No independent update timer or outbound check here.
	if !*noBrowser {
		openBrowser(a.panelURL)
	}

	binDir := strings.TrimSpace(*binDirFlag)
	if binDir == "" {
		binDir = resolveBinDir()
	}
	a.sup = newSupervisor(binDir, *configPath, "logs", launcherLog, cfg)
	a.sup.SetStateCallback(func() {
		defer func() {
			if r := recover(); r != nil {
				a.log.Error(fmt.Sprintf("托盘状态刷新异常: %v", r))
			}
		}()
		updateTrayIcon(a)
	})
	if !*noAutostart {
		if err := a.restoreStandaloneHosts(); err != nil {
			a.log.Warn("清理上次 hosts 遗留状态失败: " + err.Error())
		}
	}
	go a.trackBuildIdentity()
	if !*noAutostart {
		// migrateMu 已在 HTTP Serve 之前取得；goroutine 直接运行持有锁的核心逻辑，
		// 返回后释放，让后续 ensureMigrationReady 进入正常路径。
		// StartAll / hosts 切换仍在锁外，不扩大迁移锁的职责范围。
		go func() {
			err := func() error {
				defer a.migrateMu.Unlock()
				return a.prepareServerLocked()
			}()
			if err != nil {
				a.setRunError(err.Error())
				a.log.Error(err.Error())
				return
			}
			a.startAllAfterMigration()
		}()
	}

	systray.Run(a.onTrayReady, func() {
		a.sup.StopAll()
		defer a.sup.Close()
		a.cancel()
		if !a.externalManaged && a.cfg.Launcher.HostsSwitch {
			if err := a.restoreStandaloneHosts(); err != nil {
				a.log.Error("hosts 还原失败: " + err.Error())
			} else {
				a.log.Info("hosts 已还原为官方解析")
			}
		}
	})
}

// startAllAfterMigration 执行迁移完成后的自动启动流程，不持有 migrateMu。
func (a *app) restoreStandaloneHosts() error {
	if a.hubManaged {
		return nil
	}
	return hostsRestore(hostsFilePath())
}

func (a *app) startAllAfterMigration() {
	if err := a.sup.StartAll(); err != nil {
		a.setRunError(err.Error())
		a.log.Error("进程启动失败: " + err.Error())
		return
	}
	a.setRunError("")
	if !a.hubManaged && a.cfg.Launcher.HostsSwitch {
		if err := hostsSetLocal(hostsFilePath(), a.cfg.LoginDomains()); err != nil {
			a.log.Warn("hosts 自动切换失败（请以管理员身份运行 launcher）: " + err.Error())
		} else {
			a.log.Info("hosts 已指向本地服，launcher 退出时自动还原")
		}
	}
}

// prepareServer 是对外入口：自动持有 migrateMu（整个迁移期间的 single-flight），
// 确保只有一个 goroutine 能跑备份 → seed → 回滚。
// 其他入口（HTTP handler / 托盘）请用 ensureMigrationReady，它会 TryLock。
func (a *app) prepareServer() error {
	a.migrateMu.Lock()
	defer a.migrateMu.Unlock()
	return a.prepareServerLocked()
}

// prepareServerLocked 是迁移核心逻辑，假定调用方已持有 migrateMu。
// 不要直接调它——用 prepareServer 或 ensureMigrationReady。
func (a *app) prepareServerLocked() error {
	if a.sup == nil {
		return errors.New("监督器未初始化")
	}
	// 迁移会改写主库。外部服务端（join.exe / 一键启动服务端.cmd / 上次会话遗留）
	// 可能正占用着它，此时 seed.exe 的报错多半是「被占用」而不是「库损坏」，
	// 接着的回滚会拿快照覆盖活库。所以在动手之前先确认独占，确认不了就一次都不跑。
	if reason := a.databaseExclusiveReason(); reason != "" {
		a.setMigrationPending(true)
		msg := migrationBlockedMessage(reason)
		a.log.Warn(msg)
		return errors.New(msg)
	}
	guard := a.dataGuard()
	snap, err := a.backupDataBeforeSeed(guard)
	if err != nil {
		// 备份失败 → 迁移完全没开始，schema 肯定没升级，标记置 true 让后续 start/restart
		// 入口能看到，不会带着旧库启动服务端。
		a.setMigrationPending(true)
		return err
	}
	a.log.Info("正在初始化 rf4ss 数据库（幂等，请稍候）…")
	out, err := a.sup.RunOnce("seed.exe", "-config", a.cfgPath)
	a.logSeedOutput(out)
	if err == nil {
		a.setMigrationPending(false)
		a.log.Info("rf4ss 数据库初始化完成")
		return nil
	}

	// 库镜像被旁路文件污染时（旧版 .db 配新版 -wal，Windows 合并复制造成），
	// 清理旁路文件后重试一次即可；其他错误直接回滚，不做多余动作。
	if repaired, repairErr := supervisor.PrepareSeedRetry(guard, snap, out, a.databaseExclusiveReason); repairErr != nil {
		a.log.Error(repairErr.Error())
		err = errors.Join(err, repairErr)
	} else if repaired {
		a.log.Warn("检测到数据库旁路文件污染，已清理并重试迁移")
		retryOut, retryErr := a.sup.RunOnce("seed.exe", "-config", a.cfgPath)
		a.logSeedOutput(retryOut)
		if retryErr == nil {
			a.setMigrationPending(false)
			a.log.Info("rf4ss 数据库初始化完成（清理旁路文件后恢复）")
			return nil
		}
		err = retryErr
	}

	// seed.exe 最终失败（即便回滚也不等于 schema 升级成功）：
	// 标记置 true，确保后续 start/restart 入口不会带着旧库直接启动。
	a.setMigrationPending(true)
	a.rollbackDataAfterSeedFailure(guard, snap, err)
	return fmt.Errorf("seed.exe 初始化失败: %w", err)
}

// logSeedOutput 把 seed.exe 的输出逐行转进面板日志。
func (a *app) logSeedOutput(out []byte) {
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			a.log.Info(line)
		}
	}
}

// dataGuard 按 config 里的 sqlite.path 推出 data 目录与主库名。
// 解析不出来时返回 nil：宁可少一层保护，也不要猜错目录去删文件。
func (a *app) dataGuard() *dataguard.Guard {
	path := filepath.Clean(a.cfg.SQLitePath())
	dir := filepath.Dir(path)
	guard, err := dataguard.New(dir, filepath.Base(path), filepath.Join(dir, "backups"))
	if err != nil {
		a.log.Warn("数据保护未启用: " + err.Error())
		return nil
	}
	return guard
}

// backupDataBeforeSeed 在 seed.exe 改写主库之前备份整份 data 目录。
//
// 这里**不清理** -wal/-shm：正常重启时 WAL 里可能还有已提交但未合并的玩家
// 进度，无条件删除会静默丢数据。旁路文件只在迁移确实因库损坏失败后清理。
//
// 备份失败时**必须中止迁移**（返回 error，由 prepareServer 直接返回）：
// 「迁移失败可回滚」是这套保护对用户的承诺，而回滚完全依赖这份快照。
// 快照没建起来还照常让 seed.exe 改写主库，等于把承诺换成「出事只能听天由命」。
// 只有在没有主库（首次启动，Prepare 返回 nil 快照）时，才允许不备份继续。
func (a *app) backupDataBeforeSeed(guard *dataguard.Guard) (*dataguard.Snapshot, error) {
	if guard == nil {
		// dataGuard 解析不出目录时已经记过日志；没有主库路径可保护，按原有
		// 「宁可少一层保护也不猜错目录」的口径继续迁移。
		return nil, nil
	}
	snap, err := guard.Prepare()
	if err != nil {
		a.log.Error("备份 data 目录失败，已中止迁移（不会改写现有存档）: " + err.Error())
		return nil, fmt.Errorf("迁移前备份 data 目录失败，已中止迁移以免无法回滚: %w", err)
	}
	if snap == nil {
		// 首次启动：没有主库，无需备份。
		return nil, nil
	}
	a.log.Info(fmt.Sprintf("data 目录已备份 files=%d bytes=%d dir=%s",
		snap.Files, snap.Bytes, snap.Dir))
	return snap, nil
}

// rollbackDataAfterSeedFailure 在迁移失败后用快照还原 data 目录，
// 并把可操作的提示写进界面错误与日志，而不是只丢一句 seed 失败。
//
// 回滚是「覆盖」操作，前提同样是数据库独占：迁移开始后才会冒出外部服务端的场景
// （用户在另一个窗口把服务端拉起来了）必须当成「不能回滚」处理——覆盖一个仍被
// 写入的库，比不回滚坏得多。宁可与用户说清「快照在 snap.Dir，等你确认没人用了
// 再来恢复」，也不在背后动活库。
func (a *app) rollbackDataAfterSeedFailure(guard *dataguard.Guard, snap *dataguard.Snapshot, seedErr error) {
	if guard == nil || snap == nil {
		a.log.Error("迁移失败且没有可用备份，请手工恢复 data 目录后重试: " + seedErr.Error())
		return
	}
	if reason := a.databaseExclusiveReason(); reason != "" {
		a.log.Error("迁移失败，但" + reason + "，已跳过自动回滚以免覆盖正在使用的 data 目录；" +
			"快照仍在 " + snap.Dir + "，确认没有服务端在运行后可手动恢复: " + seedErr.Error())
		return
	}
	if err := guard.Restore(snap); err != nil {
		a.log.Error(fmt.Sprintf("迁移失败后回滚 data 目录也失败: %v（备份仍在 %s）", err, snap.Dir))
		return
	}
	a.log.Warn(fmt.Sprintf("迁移失败，已把 data 目录回滚到迁移前状态 dir=%s", snap.Dir))
}

func (a *app) setRunError(message string) {
	a.runErrMu.Lock()
	a.runErr = message
	a.runErrMu.Unlock()
}

func (a *app) runError() string {
	a.runErrMu.RLock()
	defer a.runErrMu.RUnlock()
	return a.runErr
}

func newAdminProxy(cfg *launchercfg.Config) (http.Handler, error) {
	targetText, err := cfg.AdminURL()
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(targetText)
	if err != nil {
		return nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, proxyErr error) {
		http.Error(w, "管理后台服务不可用: "+proxyErr.Error(), http.StatusBadGateway)
	}
	return http.StripPrefix("/admin", proxy), nil
}

var (
	mItemPanel   *systray.MenuItem
	mItemAdmin   *systray.MenuItem
	mItemStart   *systray.MenuItem
	mItemStop    *systray.MenuItem
	mItemRestart *systray.MenuItem
	mItemQuit    *systray.MenuItem
)

func (a *app) panelHandler(next http.Handler) http.Handler {
	if !a.hubManaged {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The authenticated admin application remains independent of panel controls.
		if !strings.HasPrefix(r.URL.Path, "/admin/") && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Method != http.MethodPost || r.Header.Get("X-RF4-Hub") != "1" || (r.URL.Path != "/api/start" && r.URL.Path != "/api/admin/retry") {
				http.Error(w, "请在 RF4 Hub 中操作", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *app) onTrayReady() {
	systray.SetIcon(iconColor(3))
	if a.hubManaged {
		systray.SetTitle("RF4 Hub")
		systray.SetTooltip("RF4 Hub 本地服务")
		systray.AddMenuItem("请在 RF4 Hub 管理服务", "打开 RF4 Hub 查看状态或停止开服").Disable()
		a.trayMu.Lock()
		a.trayReady = true
		applyTrayLocked(a.trayColor, a.trayTip)
		a.trayMu.Unlock()
		return
	} else {
		systray.SetTitle("RF4 local server")
		systray.SetTooltip("RF4 本地服务控制中心")
	}

	mItemPanel = systray.AddMenuItem("打开控制中心", "进程状态、日志与游戏管理")
	mItemAdmin = systray.AddMenuItem("打开管理后台", "打开 rf4ss 管理后台")
	systray.AddSeparator()
	mItemStart = systray.AddMenuItem("启动全部", "启动 gameserver、gateway 与 admin")
	mItemStop = systray.AddMenuItem("停止全部", "停止全部服务")
	mItemRestart = systray.AddMenuItem("重启全部", "重启全部服务")
	systray.AddSeparator()
	mItemQuit = systray.AddMenuItem("退出", "停止服务并退出")

	go func() {
		for range mItemPanel.ClickedCh {
			openBrowser(a.panelURL)
		}
	}()
	go func() {
		for range mItemAdmin.ClickedCh {
			openBrowser(a.panelURL + "#admin")
		}
	}()
	go func() {
		for range mItemStart.ClickedCh {
			go func() {
				if err := a.ensureMigrationReady(); err != nil {
					a.log.Error("托盘「启动全部」被迁移门禁挡住: " + err.Error())
					return
				}
				_ = a.sup.StartAll()
			}()
		}
	}()
	go func() {
		for range mItemStop.ClickedCh {
			a.sup.StopAll()
			a.recordMigrationStateIfExclusive()
		}
	}()
	go func() {
		for range mItemRestart.ClickedCh {
			a.sup.StopAll()
			time.Sleep(500 * time.Millisecond)
			go func() {
				a.recordMigrationStateIfExclusive()
				if err := a.ensureMigrationReady(); err != nil {
					a.log.Error("托盘「重启全部」被迁移门禁挡住: " + err.Error())
					return
				}
				_ = a.sup.StartAll()
			}()
		}
	}()
	go func() {
		for range mItemQuit.ClickedCh {
			systray.Quit()
		}
	}()

	a.trayMu.Lock()
	a.trayReady = true
	applyTrayLocked(a.trayColor, a.trayTip)
	a.trayMu.Unlock()
}

func updateTrayIcon(a *app) {
	if a.sup == nil {
		return
	}
	procs := a.sup.Status()
	running := 0
	for _, p := range procs {
		if p.State == supervisor.StateRunning {
			running++
		}
	}
	switch {
	case len(procs) > 0 && running == len(procs):
		a.setTray(0, "RF4 本地服务：全部就绪")
	case running > 0:
		a.setTray(1, fmt.Sprintf("RF4 本地服务：%d/%d 运行中", running, len(procs)))
	default:
		a.setTray(2, "RF4 本地服务：已停止")
	}
}

func (a *app) setTray(color int, tip string) {
	a.trayMu.Lock()
	defer a.trayMu.Unlock()
	a.trayColor, a.trayTip = color, tip
	if !a.trayReady {
		return
	}
	applyTrayLocked(color, tip)
}

func applyTrayLocked(color int, tip string) {
	systray.SetIcon(iconColor(color))
	systray.SetTooltip(tip)
}

func (a *app) handleStatus(w http.ResponseWriter, _ *http.Request) {
	procs := []supervisor.ProcInfo{}
	lastErr := a.runError()
	var lastFail *supervisor.Failure
	if a.sup != nil {
		procs = a.sup.Status()
		lastFail = a.sup.LastFailure()
		if lastErr == "" {
			lastErr = a.sup.LastError()
		}
	}
	adminReady := processRunning(procs, "admin") || a.externalManaged
	gamePath, gameRegion := a.gameState()
	var update *updatecheck.Result
	if a.updates != nil {
		update = a.updates.Result()
	}
	logDir := ""
	if a.sup != nil {
		if p := a.sup.LauncherLogPath(); p != "" {
			logDir = filepath.Dir(p)
		}
	}
	adminUser, _ := a.cfg.EffectiveAdminCredentials()
	writeJSON(w, map[string]any{
		"procs":           procs,
		"log_dir":         logDir,
		"last_error":      lastErr,
		"launcher_build":  launcherBuild(),
		"admin":           "/admin/",
		"admin_ready":     adminReady,
		"admin_user":      adminUser,
		"admin_error":     adminFailure(lastErr, adminReady),
		"game_path":       gamePath,
		"game_region":     gameRegion,
		"hosts":           hostsMode(hostsFilePath()),
		"current_version": serverVersion(procs),
		"version_owner":   "RF4 Hub",
		"hub_managed":     a.hubManaged,
		"update":          update,
		"update_status":   a.updateHealthSnapshot(),
		// ports 是「端口 → 占用进程」的现场快照。单独成字段而不塞进 last_error，
		// 是因为端口冲突常常还没变成错误（服务正在退避重启），但用户已经该看到它了。
		"ports": a.portStates(),
		// last_failure 是 last_error 的结构化版本：面板按 kind 选本地化文案，
		// detail 原样展示（它来自操作系统，翻译只会失真）。
		"last_failure": lastFail,
	})
}

func adminFailure(lastErr string, ready bool) string {
	if ready || !strings.Contains(strings.ToLower(lastErr), "admin") {
		return ""
	}
	return lastErr
}

func processRunning(procs []supervisor.ProcInfo, name string) bool {
	for _, p := range procs {
		if p.Name == name {
			return p.State == supervisor.StateRunning
		}
	}
	return false
}

func (a *app) handleOverview(w http.ResponseWriter, r *http.Request) {
	adminUser, _ := a.cfg.EffectiveAdminCredentials()
	procs := []supervisor.ProcInfo{}
	if a.sup != nil {
		procs = a.sup.Status()
	}
	writeJSON(w, map[string]any{
		"admin": "/admin/", "admin_user": adminUser, "host": r.Host,
		"ready": processRunning(procs, "admin") || a.externalManaged,
	})
}

// handleDataGuard 只读汇报 data 目录的备份情况与旁路文件残留，供面板第 6 节展示。
// 只读：不触发备份、不改动任何文件，避免「看一眼状态」变成副作用。
func (a *app) handleDataGuard(w http.ResponseWriter, r *http.Request) {
	guard := a.dataGuard()
	if guard == nil {
		writeJSON(w, map[string]any{"enabled": false})
		return
	}
	st := guard.Status()
	snapshots, err := guard.List()
	if err != nil {
		writeJSON(w, map[string]any{"enabled": true, "error": err.Error()})
		return
	}
	latest := ""
	if len(snapshots) > 0 {
		latest = snapshots[len(snapshots)-1]
	}
	writeJSON(w, map[string]any{
		"enabled":      true,
		"db_path":      a.cfg.SQLitePath(),
		"db_exists":    st.DBExists,
		"backup_root":  st.BackupRoot,
		"snapshots":    len(snapshots),
		"latest":       latest,
		"sidecars":     len(st.Sidecars),
		"sidecar_list": st.Sidecars,
	})
}

type saveMigrationCandidate struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Version string `json:"version"`
	DBSize  int64  `json:"db_size"`
}

func (a *app) findSaveMigrationCandidates() []saveMigrationCandidate {
	current, _ := os.Getwd()
	current = filepath.Clean(current)
	seen := map[string]bool{current: true}
	var dirs []string
	for p := filepath.Dir(current); p != current; p = filepath.Dir(p) {
		entries, err := os.ReadDir(p)
		if err == nil {
			for _, e := range entries {
				if e.IsDir() {
					dirs = append(dirs, filepath.Join(p, e.Name()))
				}
			}
		}
		if p == filepath.Dir(p) {
			break
		}
		if p != filepath.Dir(current) {
			break
		}
	}
	var out []saveMigrationCandidate
	for _, dir := range dirs {
		dir = filepath.Clean(dir)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if _, err := os.Stat(filepath.Join(dir, "config.yaml")); err != nil {
			continue
		}
		if _, flatErr := os.Stat(filepath.Join(dir, "seed.exe")); flatErr != nil {
			if _, binErr := os.Stat(filepath.Join(dir, "bin", "seed.exe")); binErr != nil {
				continue
			}
		}
		db := filepath.Join(dir, "data", filepath.Base(a.cfg.SQLitePath()))
		st, err := os.Stat(db)
		if err != nil || st.IsDir() {
			continue
		}
		version := "旧版本"
		for _, meta := range []string{"version.json", "build-manifest.json"} {
			if b, err := os.ReadFile(filepath.Join(dir, meta)); err == nil {
				var v struct {
					Version string `json:"version"`
				}
				if json.Unmarshal(b, &v) == nil && v.Version != "" {
					version = v.Version
					break
				}
			}
		}
		out = append(out, saveMigrationCandidate{Path: dir, Name: filepath.Base(dir), Version: version, DBSize: st.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (a *app) handleSaveMigrations(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, map[string]any{"current": func() string { p, _ := os.Getwd(); return p }(), "candidates": a.findSaveMigrationCandidates()})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !sameOrigin(r) {
		httpError(w, "拒绝跨站请求")
		return
	}
	mediaType, _, mediaTypeErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaTypeErr != nil || !strings.EqualFold(mediaType, "application/json") {
		httpError(w, "请求必须使用 application/json")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || strings.TrimSpace(req.Path) == "" {
		httpError(w, "请选择旧版本目录")
		return
	}
	if !a.migrateMu.TryLock() {
		httpError(w, "迁移正在进行中，请稍候")
		return
	}
	defer a.migrateMu.Unlock()
	if reason := a.databaseExclusiveReason(); reason != "" {
		httpError(w, migrationBlockedMessage(reason))
		return
	}
	requested := filepath.Clean(req.Path)
	allowed := false
	for _, candidate := range a.findSaveMigrationCandidates() {
		if filepath.Clean(candidate.Path) == requested {
			allowed = true
			break
		}
	}
	if !allowed {
		httpError(w, "旧版本目录未通过扫描，请先重新扫描")
		return
	}
	if err := a.checkSaveMigrationSource(requested); err != nil {
		httpError(w, err.Error())
		return
	}
	guard := a.dataGuard()
	if guard == nil {
		httpError(w, "无法确定当前 data 目录")
		return
	}
	snap, err := guard.Backup()
	if err != nil {
		httpError(w, "迁移前备份失败: "+err.Error())
		return
	}
	if err := a.checkSaveMigrationSource(requested); err != nil {
		httpError(w, err.Error()+"；迁移前存档备份位于 "+snap.Dir)
		return
	}
	if reason := a.databaseExclusiveReason(); reason != "" {
		httpError(w, migrationBlockedMessage(reason))
		return
	}
	if err := guard.ImportFrom(filepath.Join(requested, "data")); err != nil {
		a.reportSaveMigrationFailure(w, guard, snap, fmt.Errorf("导入旧版本存档失败: %w", err))
		return
	}
	a.setMigrationPending(true)
	if err := a.prepareServerLocked(); err != nil {
		// prepareServerLocked 在导入后会为 seed 再建一份快照；手动迁移失败时，
		// 用户真正需要恢复的是点击「迁移」前的当前存档，而不是导入后的旧存档。
		a.reportSaveMigrationFailure(w, guard, snap, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (a *app) reportSaveMigrationFailure(w http.ResponseWriter, guard *dataguard.Guard, snap *dataguard.Snapshot, err error) {
	message := err.Error()
	if reason := a.databaseExclusiveReason(); reason != "" {
		message += "；检测到" + reason + "，已跳过自动恢复；原存档备份位于 " + snap.Dir
		a.setMigrationPending(true)
		a.log.Error(message)
	} else {
		restore := (*dataguard.Guard).RestoreExact
		if a.restoreSaveMigrationFn != nil {
			restore = a.restoreSaveMigrationFn
		}
		if restoreErr := restore(guard, snap); restoreErr != nil {
			message += fmt.Sprintf("；恢复迁移前存档失败，当前存档可能不完整: %v（备份位于 %s）", restoreErr, snap.Dir)
			a.setMigrationPending(true)
			a.log.Error(message)
		}
	}
	httpError(w, message)
}

// handleOpenBackupDir 在资源管理器里打开备份目录，便于用户手工取回旧存档。
// 只打开目录，不做任何删除或还原动作。
func (a *app) handleOpenBackupDir(w http.ResponseWriter, r *http.Request) {
	guard := a.dataGuard()
	if guard == nil {
		httpError(w, "数据保护未启用")
		return
	}
	if err := os.MkdirAll(guard.BackupRoot, 0o755); err != nil {
		httpError(w, "创建备份目录失败: "+err.Error())
		return
	}
	openBrowser(guard.BackupRoot)
	writeJSON(w, map[string]any{"opened": guard.BackupRoot})
}

func (a *app) handleHosts(w http.ResponseWriter, r *http.Request) {
	path := hostsFilePath()
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{"mode": hostsMode(path)})
	case http.MethodPost:
		mode := r.URL.Query().Get("mode")
		var err error
		switch mode {
		case "local":
			err = hostsSetLocal(path, a.cfg.LoginDomains())
		case "official":
			err = hostsRestore(path)
		default:
			httpError(w, "mode 必须是 local 或 official")
			return
		}
		if err != nil {
			httpError(w, "hosts 写入失败（请以管理员身份运行 launcher）: "+err.Error())
			return
		}
		a.log.Info("hosts 指向已切换为 " + map[string]string{"local": "本地服务器", "official": "官方服务器"}[mode])
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (a *app) handleLogs(w http.ResponseWriter, r *http.Request) {
	if a.sup == nil {
		writeJSON(w, map[string]any{"lines": []string{}, "next": 0})
		return
	}
	name := r.URL.Query().Get("name")
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	lines, next := a.sup.Logs(name, since)
	writeJSON(w, map[string]any{"lines": lines, "next": next})
}

func (a *app) actionHandler(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.sup == nil {
			httpError(w, "服务初始化中，请稍候")
			return
		}
		name := r.URL.Query().Get("name")
		var err error
		switch action {
		case "stop":
			if name == "" {
				a.sup.StopAll()
				a.recordMigrationStateIfExclusive()
			} else {
				err = a.sup.StopOne(name)
				if err == nil && len(a.supervisedRunning()) == 0 {
					a.recordMigrationStateIfExclusive()
				}
			}
		case "start", "restart":
			if action == "restart" && name == "" {
				// 只有整组重启才接管外部进程，StopAll 只能停止已托管的进程。
				a.adoptExternalServers()
				a.sup.StopAll()
				time.Sleep(500 * time.Millisecond)
				a.recordMigrationStateIfExclusive()
				// 重启路径在 ensureMigrationReady 之前必须先确认独占——
				// adoptExternalServers 刚结束完外部进程，Kill 返回只代表指令已下达，
				// 端口释放有个窗口。migrationIsPending() 已被迁移失败场景置 true，
				// 此时 ensureMigrationReady → prepareServer → databaseExclusiveReason 仍然
				// 会挡住正在退出的进程。
				if a.migrationIsPending() {
					if reason := a.waitDataExclusive(3 * time.Second); reason != "" {
						a.setMigrationPending(true)
						err = errors.New(migrationBlockedMessage(reason))
						break
					}
				}
			}
			// 单组件启动和重启也不能绕过迁移检查。
			if err = a.ensureMigrationReady(); err != nil {
				break
			}
			switch {
			case name == "":
				err = a.sup.StartAll()
			case action == "restart":
				err = a.sup.RestartOne(name)
			default:
				err = a.sup.StartOne(name)
			}
		}
		if err != nil {
			actionError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *app) handleAdmin(w http.ResponseWriter, r *http.Request) {
	if !a.externalManaged && (a.sup == nil || !processRunning(a.sup.Status(), "admin")) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>管理后台未就绪</title><style>body{background:#09111d;color:#e8f0f8;font:15px/1.7 "Segoe UI",sans-serif;padding:48px}</style><h2>管理后台尚未就绪</h2><p>请返回“运行控制”查看 admin.exe 的状态并重试。</p>`)
		return
	}
	a.admin.ServeHTTP(w, r)
}

func (a *app) handleAdminRetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if a.sup == nil {
		httpError(w, "服务初始化中，请稍候")
		return
	}
	// 管理后台重试也不能绕过迁移：schema 没升级时 admin.exe 起来也连不上库。
	if err := a.ensureMigrationReady(); err != nil {
		httpError(w, err.Error())
		return
	}
	if err := a.sup.RestartOne("admin"); err != nil {
		httpError(w, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// An assistant build number is never a server release.
func serverVersion(procs []supervisor.ProcInfo) string {
	var first *supervisor.BuildInfo
	mixed := false
	seen := map[string]bool{}
	for _, p := range procs {
		if p.Name != "gameserver" && p.Name != "gateway" && p.Name != "admin" {
			continue
		}
		if seen[p.Name] || p.State != supervisor.StateRunning || p.RunningBuild == nil || p.RunningBuild.Version == "" {
			return "unknown"
		}
		seen[p.Name] = true
		b := p.RunningBuild
		if first == nil {
			first = b
		} else if first.Version != b.Version || first.Commit != b.Commit ||
			first.OverlayCommit != b.OverlayCommit || first.OverlayAPI != b.OverlayAPI {
			mixed = true
		}
	}
	if len(seen) != 3 {
		return "unknown"
	}
	if mixed {
		return "mixed"
	}
	return first.Version
}

func launcherBuild() map[string]string {
	version, buildts, commit, source := buildinfo.MetricLabels()
	return map[string]string{"version": version, "buildts": buildts, "commit": commit, "source": source}
}

func (a *app) trackBuildIdentity() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	warned := map[string]bool{}
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
		}
		if a.sup == nil {
			continue
		}
		a.sup.RefreshBuilds()
		for _, p := range a.sup.Status() {
			if p.ExeChanged && !warned[p.Name] {
				a.log.Warn(fmt.Sprintf("%s.exe 已被替换，但当前运行的仍是启动时那份（pid=%d，自报版本 %s）；重启后才会切到新构建",
					p.Name, p.PID, buildVersionOf(p.RunningBuild)))
			}
			warned[p.Name] = p.ExeChanged
		}
	}
}

func buildVersionOf(b *supervisor.BuildInfo) string {
	if b == nil || b.Version == "" {
		return "未知"
	}
	return b.Version
}

func newSupervisor(binDir, configPath, logDir string, launcherLog *logging.File, cfg *launchercfg.Config) *supervisor.Supervisor {
	sup := supervisor.New(binDir, configPath, logDir)
	// 健康检查必须打配置里真正的观测端口：端口被平移或改写过以后，
	// 用写死的默认值会把已经起来的进程判成「健康检查超时」。
	if cfg != nil {
		sup.SetObsAddrs(cfg.GatewayObsAddr(), cfg.GameObsAddr(), cfg.AdminObsAddr())
	}
	sup.SetLauncherLog(launcherLog)
	return sup
}

type panelLogger struct{ f *logging.File }

func (l panelLogger) Info(m string) {
	fmt.Println("launcher:", m)
	l.write("launcher: " + m)
}

func (l panelLogger) Warn(m string) {
	fmt.Println("launcher WARN:", m)
	l.write("launcher WARN: " + m)
}

func (l panelLogger) Error(m string) {
	fmt.Println("launcher ERROR:", m)
	l.write("launcher ERROR: " + m)
}

func (l panelLogger) write(line string) {
	if l.f == nil {
		return
	}
	_ = l.f.WriteLine(time.Now().Format("15:04:05") + " " + line)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func actionError(w http.ResponseWriter, err error) {
	if errors.Is(err, supervisor.ErrUnknownProcess) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	httpError(w, err.Error())
}

func normalizeLocal(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	ip := net.ParseIP(host)
	if host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func mustExePath() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe
}

func openBrowser(target string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
}

func showFatal(msg string, err error) {
	text := msg + ": " + err.Error()
	panelLogger{}.Error(text)
	_ = os.WriteFile("launcher_error.log", []byte(text+"\n"), 0o644)
	if f, ferr := logging.OpenFile(filepath.Join("logs", "launcher.log")); ferr == nil {
		_ = f.WriteLine(time.Now().Format("15:04:05") + " launcher FATAL: " + text)
		_ = f.Close()
	}
}

func resolveWorkDir(configPath string) string {
	candidates := []string{"."}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, dir, filepath.Dir(dir))
	}
	for _, dir := range candidates {
		full := configPath
		if dir != "." {
			full = filepath.Join(dir, configPath)
		}
		if _, err := os.Stat(full); err == nil {
			if dir == "." {
				return ""
			}
			return dir
		}
	}
	return ""
}

// serverExeNames 是 launcher 需要找的服务端程序（由 rf4ss 发布包提供）。
// 用 seed.exe 作为探针：它在四个里一定存在，且不像 gateway/gameserver 那样
// 可能被别的软件同名占用。
const serverProbeExe = "seed.exe"

// resolveBinDir 决定去哪里找 rf4ss 的四个服务端程序。
//
// 为什么不能只看 launcher 同目录：两个仓库各自的标准布局不一样，而且方向是双向的。
//   - rf4ss 自己打的包（package-server.ps1）：服务端与 launcher 平铺在同一层；
//   - RF4 Hub 的标准包（package-launcher.ps1）：客户端工具在 bin\ 下，服务端不在包里；
//   - rf4ss 嵌入 RF4 Hub 的完整包（stage_ofcl_package.py）：launcher 在 bin\、服务端在上一层；
//   - 反过来把 launcher 放在根、服务端放 bin\：
//     服务端在 exeDir\bin\。
//
// 只认「平铺」这一种布局时，后两种会直接在启动第一步报「找不到 seed.exe」，
// 而那时面板还没起来，用户只看得到 [gateway] 之类的重启日志。
// 因此候选清单必须同时覆盖「往下找 bin\」和「往上找一层」两个方向。
func resolveBinDir() string {
	exeDir := filepath.Dir(mustExePath())
	parent := filepath.Dir(exeDir)
	candidates := []string{
		exeDir,                       // 平铺：  <dir>\launcher.exe + <dir>\seed.exe
		filepath.Join(exeDir, "bin"), // 下探：<dir>\launcher.exe + <dir>\bin\seed.exe
		parent,                       // 上探：  <dir>\bin\launcher.exe + <dir>\seed.exe
		filepath.Join(parent, "bin"), // 斜上：<dir>\x\launcher.exe + <dir>\bin\seed.exe
		".",
	}
	seen := map[string]bool{}
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		key := filepath.Clean(dir)
		if seen[key] {
			continue
		}
		seen[key] = true
		if _, err := os.Stat(filepath.Join(dir, serverProbeExe)); err == nil {
			if dir == "." {
				if wd, err := os.Getwd(); err == nil {
					return wd
				}
				return exeDir
			}
			return dir
		}
	}
	return exeDir
}
