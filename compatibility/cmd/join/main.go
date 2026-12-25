//go:build windows

// Command join is the Hub session worker. Only Hub owns the player interface.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/OpenFisherCommunity/RF4_HUB/compatibility/internal/joini18n"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type config struct {
	// Host/Port 只来自本次运行时解析，不写入 join.json；旧文件中的同名字段继续忽略。
	Host           string `json:"-"`
	Port           int    `json:"-"`
	Server         string `json:"server,omitempty"`
	Account        string `json:"account,omitempty"`
	ConfigURL      string `json:"config_url,omitempty"`
	ConfigKey      string `json:"config_key,omitempty"`
	Cert           string `json:"cert"`
	GamePath       string `json:"game_path"`
	Region         string `json:"region,omitempty"`
	Language       string `json:"language,omitempty"`
	SystemLanguage string `json:"system_language,omitempty"`
	Theme          string `json:"theme,omitempty"`
	AccentColor    string `json:"accent_color,omitempty"`

	// 以下字段仅用于区分本地持久化值与本次远程/命令行结果，不参与 JSON 序列化。
	certPEM            []byte
	localCert          string
	localRegion        string
	regionFromLocal    bool
	certFromLocal      bool
	configURLFromLocal bool
	configKeyFromLocal bool
}

const appTitle = "RF4 开源版启动器"

var (
	modKernel               = windows.NewLazySystemDLL("kernel32.dll")
	modUser32               = windows.NewLazySystemDLL("user32.dll")
	modShell32              = windows.NewLazySystemDLL("shell32.dll")
	procMessage             = modUser32.NewProc("MessageBoxW")
	procShellExe            = modShell32.NewProc("ShellExecuteW")
	procMultiByteToWideChar = modKernel.NewProc("MultiByteToWideChar")
)

const (
	mbOK        = 0x00000000
	mbIconError = 0x00000010
	mbIconInfo  = 0x00000040
)

func messageBox(text, title string, flags uint32) {
	logfAsync("弹窗[%s] %s", title, text)
	text = joinText(text)
	if flags&mbIconError != 0 && logPath != "" {
		text += "\n\n" + joinText("日志文件：") + logPath
	}
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(joinText(title))
	procMessage.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), uintptr(flags))
}

// The desktop owns the executable. A managed local login keeps configuration,
// logs and content manifests in the selected world's server/bin directory.
func managedLoginDir(root, id, cwd string) string {
	if !filepath.IsAbs(root) || id == "" || !strings.EqualFold(filepath.Base(root), id) {
		return ""
	}
	bin := filepath.Join(root, "server", "bin")
	if !strings.EqualFold(filepath.Clean(cwd), bin) {
		return ""
	}
	return bin
}

func exeDir() string {
	if os.Getenv("RF4_HUB_MANAGED") == "1" && os.Getenv("RF4_HUB_SURFACE") == "hub" {
		if cwd, err := os.Getwd(); err == nil {
			if bin := managedLoginDir(os.Getenv("RF4_HUB_WORLD_ROOT"), os.Getenv("RF4_HUB_WORLD_ID"), cwd); bin != "" {
				return bin
			}
		}
	}
	p, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(p)
}

func configPath() string {
	return configPathFor(exeDir(), runtimeCacheDir())
}

func loadConfig() (config, string) {
	return loadConfigWithPrefs(configPath(), exeDir(), runtimeCacheDir())
}

func loadConfigWithPrefs(path, exe, cacheDir string) (config, string) {
	cfg, outPath, hasExplicitTheme, cfgMod := loadConfigAtWithMeta(path, exe)
	// 无旁注配置时 join.json 也在共享缓存中，不能从其他安装继承配色。
	if !strings.EqualFold(filepath.Clean(path), filepath.Join(exe, "join.json")) || !hasExplicitTheme {
		cfg.Theme, cfg.AccentColor = defaultThemeID, ""
		hasExplicitTheme = false
	}
	if prefs, prefsMod, ok := loadThemePrefs(themeCacheDir(cacheDir, exe)); ok {
		if !hasExplicitTheme || cfgMod.IsZero() || prefsMod.After(cfgMod) {
			cfg.Theme = prefs.Theme
			cfg.AccentColor = prefs.AccentColor
		}
	}
	return cfg, outPath
}

func loadConfigAtWithMeta(path, exe string) (config, string, bool, time.Time) {
	packaged := packagedDefaults()
	cfg := packaged
	cfg.Cert = filepath.Join(exe, "server.crt")
	cfg.localCert = "server.crt"
	cfg.localRegion = ""
	hasExplicitTheme := false
	var cfgMod time.Time
	if info, err := os.Stat(path); err == nil {
		cfgMod = info.ModTime()
	}
	if b, err := os.ReadFile(path); err == nil {
		var raw config
		if json.Unmarshal([]byte(strings.TrimPrefix(string(b), "\ufeff")), &raw) == nil {
			cfg.GamePath = raw.GamePath
			if strings.TrimSpace(raw.Server) != "" {
				cfg.Server = strings.TrimSpace(raw.Server)
			}
			if strings.TrimSpace(raw.Account) != "" {
				cfg.Account = strings.TrimSpace(raw.Account)
			}
			if strings.TrimSpace(raw.ConfigURL) != "" {
				cfg.ConfigURL, cfg.configURLFromLocal = raw.ConfigURL, true
			}
			if strings.TrimSpace(raw.ConfigKey) != "" {
				cfg.ConfigKey, cfg.configKeyFromLocal = raw.ConfigKey, true
			}
			if strings.TrimSpace(raw.Region) != "" {
				cfg.Region, cfg.localRegion, cfg.regionFromLocal = raw.Region, raw.Region, true
			}
			if strings.TrimSpace(raw.Cert) != "" {
				cfg.Cert, cfg.localCert, cfg.certFromLocal = raw.Cert, raw.Cert, true
			}
			cfg.Language = joini18n.Normalize(raw.Language)
			cfg.SystemLanguage = primaryLanguageSubtag(raw.SystemLanguage)
			if strings.TrimSpace(raw.Theme) != "" {
				hasExplicitTheme = true
			}
			cfg.Theme = normalizeThemeID(raw.Theme)
			cfg.AccentColor = normalizeHexColor(raw.AccentColor)
		}
	}
	if !filepath.IsAbs(cfg.Cert) {
		cfg.Cert = filepath.Join(exe, cfg.Cert)
	}
	return cfg, path, hasExplicitTheme, cfgMod
}

func saveConfig(path string, cfg config) error {
	return saveConfigAt(path, cfg, exeDir())
}

func saveConfigAt(path string, cfg config, exe string) error {
	stored := cfg
	stored.certPEM = nil
	// 远程缓存路径和命令行/环境变量证书只对本次运行有效，不能写回玩家配置。
	if !cfg.certFromLocal {
		stored.Cert = cfg.localCert
		if strings.TrimSpace(stored.Cert) == "" {
			stored.Cert = "server.crt"
		}
	}
	if rel, err := filepath.Rel(exe, stored.Cert); err == nil && !strings.HasPrefix(rel, "..") {
		stored.Cert = rel
	}
	// 仅保留 join.json 中原本显式配置的本地区域，
	// 未显式配置时留空，确保后续启动继续随电脑 Windows 语言自动匹配。
	if !cfg.regionFromLocal {
		stored.Region = cfg.localRegion
	}
	b, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func hostsPath() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, `System32\drivers\etc\hosts`)
}

var activeRF4Host = regexp.MustCompile(`(?mi)^\s*(?:\d{1,3}(?:\.\d{1,3}){3}|[0-9a-f:.]+)\s+api\.rf4game\.(?:ru|com)\s*$`)

// rewriteHosts replaces active api.rf4game.* host entries with the target IP.
// Commented lines and unrelated entries are preserved.
func rewriteHosts(text, ip string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines)+5)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#") && activeRF4Host.MatchString(trimmed) {
			continue
		}
		out = append(out, line)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	out = append(out,
		"",
		"# RF4 local server",
		ip+" api.rf4game.ru",
		ip+" api.rf4game.com",
		"",
	)
	return strings.Join(out, "\r\n")
}

func hostsHas(ip string) bool {
	b, err := os.ReadFile(hostsPath())
	if err != nil {
		return false
	}
	found := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if fields[0] != ip {
			continue
		}
		if fields[1] == "api.rf4game.ru" || fields[1] == "api.rf4game.com" {
			found[fields[1]] = true
		}
	}
	return found["api.rf4game.ru"] && found["api.rf4game.com"]
}

func applyHosts(ip string) error {
	ip = strings.TrimSpace(ip)
	parsed := net.ParseIP(strings.Trim(ip, "[]"))
	if parsed == nil {
		return fmt.Errorf("不是有效的 IP 地址: %s", ip)
	}
	ip = parsed.String()
	path := hostsPath()
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	backup := fmt.Sprintf("%s.rf4-backup-%s", path, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(backup, b, 0o644); err != nil {
		return fmt.Errorf("备份 hosts 失败: %w", err)
	}
	return os.WriteFile(path, []byte(rewriteHosts(string(b), ip)), 0o644)
}

// runElevatedArgs 以管理员权限重新运行本程序，并把 args 原样传给子进程。
func runElevatedArgs(args string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	argPtr, _ := windows.UTF16PtrFromString(args)
	ret, _, callErr := procShellExe.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(argPtr)),
		0,
		1,
	)
	if ret <= 32 {
		return fmt.Errorf("请求管理员权限失败: %v (code %d)", callErr, ret)
	}
	return nil
}

func runElevated(ip string) error {
	if managedJoin() {
		return changeManagedHosts(ip)
	}
	// 已经是管理员时直接写 hosts，避免多余的 UAC 提示。
	if windows.GetCurrentProcessToken().IsElevated() {
		return applyHosts(ip)
	}
	if err := runElevatedArgs(`--apply-hosts ` + ip); err != nil {
		return err
	}
	for i := 0; i < 200; i++ {
		if hostsHas(ip) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("等待 hosts 写入超时")
}

func decodeCodePage(cp uint32, b []byte) (string, bool) {
	if len(b) == 0 {
		return "", true
	}
	n, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp), 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, 0,
	)
	if n == 0 {
		return "", false
	}
	buf := make([]uint16, n)
	written, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp), 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)),
		uintptr(unsafe.Pointer(&buf[0])), n,
	)
	if written == 0 {
		return "", false
	}
	return strings.TrimSpace(string(utf16.Decode(buf[:written]))), true
}

func decodeConsoleOutput(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	norm := func(s string) string {
		return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	}
	if utf8.Valid(raw) {
		return norm(string(raw))
	}
	const (
		cpACP = 0
		cpOEM = 1
	)
	if s, ok := decodeCodePage(cpOEM, raw); ok && s != "" {
		return norm(s)
	}
	if s, ok := decodeCodePage(cpACP, raw); ok && s != "" {
		return norm(s)
	}
	return norm(string(raw))
}

func applyMachineCert(cert string) error {
	if _, err := os.Stat(cert); err != nil {
		return fmt.Errorf("找不到证书: %s", cert)
	}
	cmd := exec.Command("certutil.exe", "-addstore", "-f", "Root", cert)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("安装系统根证书失败: %v\n%s", err, decodeConsoleOutput(out))
	}
	return nil
}

func ensureCert(cert string) error {
	if managedJoin() {
		leaf, err := readCertificate(cert)
		if err != nil || leaf.IsCA || leaf.VerifyHostname("api.rf4game.ru") != nil {
			return fmt.Errorf("房间证书不符合要求。")
		}
		if certInStore(certSHA1(leaf)) {
			return nil
		}
		if err = rememberManagedCert(leaf); err != nil {
			return err
		}
		cmd := exec.Command("certutil.exe", "-addstore", "-user", "Root", cert)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if cmd.Run() != nil || !certInUserStore(certSHA1(leaf)) {
			return fmt.Errorf("本次连接未获授权。")
		}
		return nil
	}
	if _, err := os.Stat(cert); err != nil {
		return fmt.Errorf("找不到证书: %s", cert)
	}
	cmd := exec.Command("certutil.exe", "-addstore", "-f", "-user", "Root", cert)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	userOut := decodeConsoleOutput(out)
	if windows.GetCurrentProcessToken().IsElevated() {
		if mErr := applyMachineCert(cert); mErr == nil {
			return nil
		} else {
			return fmt.Errorf("安装证书失败: %v（%s）；系统根存储也失败: %v", err, userOut, mErr)
		}
	}
	thumb, thumbErr := certThumbprint(cert)
	if elevErr := runElevatedArgs(fmt.Sprintf(`--apply-cert "%s"`, cert)); elevErr != nil {
		return fmt.Errorf("安装证书失败: %v（%s）；请求管理员权限安装也被拒绝: %v", err, userOut, elevErr)
	}
	if thumbErr == nil && thumb != "" {
		for i := 0; i < 150; i++ {
			if certInStore(thumb) {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
	} else {
		time.Sleep(1500 * time.Millisecond)
		return nil
	}
	return fmt.Errorf("等待管理员安装证书超时（用户存储错误: %s）", userOut)
}

func isGameExe(path string) bool {
	if path == "" {
		return false
	}
	if !strings.EqualFold(filepath.Base(path), "rf4_x64.exe") {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func steamPath() string {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Valve\Steam`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	value, _, err := key.GetStringValue("SteamPath")
	if err != nil {
		return ""
	}
	return filepath.FromSlash(value)
}

func steamLibraries(steam string) []string {
	libs := []string{steam}
	b, ok := readFileQuick(filepath.Join(steam, `steamapps\libraryfolders.vdf`), 500*time.Millisecond)
	if !ok {
		return libs
	}
	re := regexp.MustCompile(`"path"\s+"([^"]+)"`)
	for _, match := range re.FindAllStringSubmatch(string(b), -1) {
		p := strings.ReplaceAll(match[1], `\\`, `\`)
		libs = append(libs, filepath.FromSlash(p))
	}
	return uniqueStrings(libs)
}

// readFileQuick 给可能位于网络盘/离线盘的读取加超时，避免自动识别卡住。
func readFileQuick(path string, timeout time.Duration) ([]byte, bool) {
	ch := make(chan []byte, 1)
	go func() {
		b, err := os.ReadFile(path)
		if err != nil {
			ch <- nil
			return
		}
		ch <- b
	}()
	select {
	case b := <-ch:
		return b, b != nil
	case <-time.After(timeout):
		return nil, false
	}
}

// quickStat 给可能位于网络盘/离线盘的路径查询加超时，避免阻塞启动或诊断。
func quickStat(path string) (os.FileInfo, bool) {
	ch := make(chan os.FileInfo, 1)
	go func() {
		info, err := os.Stat(path)
		if err != nil {
			ch <- nil
			return
		}
		ch <- info
	}()
	select {
	case info := <-ch:
		return info, info != nil
	case <-time.After(400 * time.Millisecond):
		return nil, false
	}
}

func quickIsGameExe(path string) bool {
	if path == "" {
		return false
	}
	if !strings.EqualFold(filepath.Base(path), "rf4_x64.exe") {
		return false
	}
	info, ok := quickStat(path)
	return ok && info.Mode().IsRegular()
}

func driveReady(root string) bool {
	ch := make(chan bool, 1)
	go func() {
		_, err := os.Stat(root)
		ch <- err == nil
	}()
	select {
	case ok := <-ch:
		return ok
	case <-time.After(250 * time.Millisecond):
		return false
	}
}

func installLocations() []string {
	type root struct {
		key  registry.Key
		path string
	}
	roots := []root{
		{registry.LOCAL_MACHINE, `Software\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.LOCAL_MACHINE, `Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall`},
	}
	var out []string
	for _, root := range roots {
		parent, err := registry.OpenKey(root.key, root.path, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, _ := parent.ReadSubKeyNames(-1)
		parent.Close()
		for _, name := range names {
			key, err := registry.OpenKey(root.key, root.path+`\`+name, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			display, _, _ := key.GetStringValue("DisplayName")
			location, _, _ := key.GetStringValue("InstallLocation")
			icon, _, _ := key.GetStringValue("DisplayIcon")
			key.Close()
			lower := strings.ToLower(display)
			if !strings.Contains(lower, "russian fishing") && !strings.Contains(lower, "rf4") {
				continue
			}
			if location != "" {
				location = strings.Trim(location, `"`)
				out = append(out,
					filepath.Join(location, "rf4_x64.exe"),
					filepath.Join(location, `rf4game\Game\rf4_x64.exe`),
				)
			}
			icon = strings.Trim(icon, `"`)
			if strings.EqualFold(filepath.Base(icon), "rf4_x64.exe") {
				out = append(out, icon)
			}
		}
	}
	return out
}

func findGame() string {
	candidates := []string{}
	if steam := steamPath(); steam != "" {
		for _, lib := range steamLibraries(steam) {
			for _, rel := range []string{
				`steamapps\common\RussianFishing4\rf4_x64.exe`,
				`steamapps\common\Russian Fishing 4\rf4_x64.exe`,
			} {
				candidates = append(candidates, filepath.Join(lib, rel))
			}
		}
	}
	for _, env := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		if env != "" {
			candidates = append(candidates, filepath.Join(env, `Steam\steamapps\common\RussianFishing4\rf4_x64.exe`))
		}
	}
	for _, drive := range []string{"C:", "D:", "E:", "F:", "G:", "H:"} {
		if !driveReady(drive + `\`) {
			continue
		}
		for _, base := range []string{"SteamLibrary", "Steam"} {
			candidates = append(candidates,
				filepath.Join(drive+`\`, base, `steamapps\common\RussianFishing4\rf4_x64.exe`),
				filepath.Join(drive+`\`, base, `steamapps\common\Russian Fishing 4\rf4_x64.exe`),
			)
		}
		for _, rel := range []string{
			`Games\RussianFishing4\rf4_x64.exe`,
			`Games\RussianFishing4\Game\rf4_x64.exe`,
			`Games\rf4game\Game\rf4_x64.exe`,
			`Games\RF4\rf4_x64.exe`,
			`Games\RF4\Game\rf4_x64.exe`,
			`RF4\rf4_x64.exe`,
			`RF4\Game\rf4_x64.exe`,
			`RussianFishing4\rf4_x64.exe`,
			`RussianFishing4\Game\rf4_x64.exe`,
		} {
			candidates = append(candidates, filepath.Join(drive+`\`, rel))
		}
	}
	candidates = append(candidates, installLocations()...)
	for _, candidate := range uniqueStrings(candidates) {
		if quickIsGameExe(candidate) {
			return candidate
		}
	}
	return ""
}

func launchGame(game, region string) (*exec.Cmd, error) {
	cmd := exec.Command(game, "-region", region)
	cmd.Dir = filepath.Dir(game)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func readRecentUnityPlayerLog(userProfile string, since time.Time, maxLines int) (string, string) {
	if strings.TrimSpace(userProfile) == "" || maxLines <= 0 {
		return "", ""
	}
	candidates := []string{
		filepath.Join(userProfile, "AppData", "LocalLow", "RussianFishingLLC", "RussianFishing4CN", "Player.log"),
		filepath.Join(userProfile, "AppData", "LocalLow", "RussianFishingLLC", "RussianFishing4Steam", "Player.log"),
	}
	var bestPath string
	var bestMod time.Time
	cutoff := since.Add(-10 * time.Second)
	for _, p := range candidates {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() || st.ModTime().Before(cutoff) {
			continue
		}
		if bestPath == "" || st.ModTime().After(bestMod) {
			bestPath = p
			bestMod = st.ModTime()
		}
	}
	if bestPath == "" {
		return "", ""
	}
	f, err := os.Open(bestPath)
	if err != nil {
		return bestPath, ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 64<<10 {
		_, _ = f.Seek(-64<<10, 2)
	}
	buf := make([]byte, 64<<10)
	n, _ := f.Read(buf)
	text := strings.ReplaceAll(string(buf[:n]), "\r\n", "\n")
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return bestPath, strings.Join(lines, "\n")
}

func formatGameExitHint(game string, exitCode int, alreadyRunning bool, playerLogPath, logTail string) string {
	codeText := fmt.Sprintf("%d", exitCode)
	if exitCode != 0 {
		codeText = fmt.Sprintf("%d (0x%X)", exitCode, uint32(exitCode))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "游戏启动后立即退出（退出码 %s）。", codeText)
	switch {
	case alreadyRunning:
		b.WriteString("\n原因提示：启动前检测到后台已有 rf4_x64.exe 进程，游戏可能因单开限制自动退出，请先在任务管理器结束旧进程后重试。")
	case exitCode == 0 && strings.Contains(strings.ToLower(game), "steamapps"):
		b.WriteString("\n原因提示：检测到为 Steam 目录下的客户端且进程以 0 迅速退出；请先确认 Steam 客户端已在后台启动并登录，或检查游戏目录权限/杀毒软件拦截。")
	default:
		b.WriteString("\n原因提示：游戏进程启动后迅速退出，请检查 Steam 登录状态（如使用 Steam 版）、游戏目录完整性或杀毒软件拦截。")
	}
	if logTail != "" {
		b.WriteString("\n\nUnity Player.log")
		if playerLogPath != "" {
			b.WriteString(" (" + playerLogPath + ")")
		}
		b.WriteString("：\n" + logTail)
	}
	return b.String()
}

func monitorGameStartup(cmd *exec.Cmd, waitCh <-chan error, grace time.Duration, checkRunning func() bool) (exited bool, exitCode int, handoff bool) {
	select {
	case err := <-waitCh:
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				exitCode = ee.ExitCode()
			} else {
				exitCode = -1
			}
		}
		if checkRunning != nil {
			time.Sleep(400 * time.Millisecond)
			if checkRunning() {
				return true, exitCode, true
			}
		}
		return true, exitCode, false
	case <-time.After(grace):
		return false, 0, false
	}
}

// 登录固定走本机 443（客户端硬编码），由 TLS 代理转成 TLS 1.3 访问服务器。

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "--hub-session" {
		os.Exit(serveHubSession(os.Stdin, os.Stdout, os.Args[2:]))
	}
	if len(os.Args) == 2 && os.Args[1] == "--hub-restore-hosts" {
		if applyManagedHosts("") != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--hub-apply-hosts" {
		if applyManagedHosts(os.Args[2]) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 1 && !diagnoseRequested() {
		return
	}
	setJoinLanguage(resolveJoinLanguage(scanLanguageArg(os.Args[1:]), joinLanguageFromEnv(), ""))

	// 诊断模式：RF4诊断.exe（或 --diagnose）只做只读检查，不写日志、不改系统。
	if diagnoseRequested() {
		saved, _ := loadConfig()
		reconcileStartupLanguage(&saved, systemPrimaryLanguage())
		setJoinLanguage(resolveJoinLanguage(scanLanguageArg(os.Args[1:]), joinLanguageFromEnv(), saved.Language))
		os.Exit(runDiagnose())
	}

	initLogging()
	logf("=== " + appTitle + " 启动 ===")
	logEnv()
	// 老版本把登录凭据写在可执行文件目录；打包分发会把它们一起带走，
	// 导致收到包的人登录到打包者的账号。启动时主动清掉残留。
	purgeExeLocalSecrets(exeDir(), logf)
	defer func() {
		if r := recover(); r != nil {
			logPanic("main", r)
			messageBox(fmt.Sprintf("程序发生异常：%v", r), appTitle, mbOK|mbIconError)
		}
	}()

	if len(os.Args) >= 3 && os.Args[1] == "--apply-hosts" {
		logf("模式: --apply-hosts %s", os.Args[2])
		if err := applyHosts(os.Args[2]); err != nil {
			logf("写入 hosts 失败: %v", err)
			messageBox(err.Error(), appTitle, mbOK|mbIconError)
			os.Exit(1)
		}
		logf("写入 hosts 完成")
		return
	}
	if len(os.Args) >= 3 && os.Args[1] == "--apply-cert" {
		logf("模式: --apply-cert %s", os.Args[2])
		if err := applyMachineCert(os.Args[2]); err != nil {
			logf("安装系统根证书失败: %v", err)
			messageBox(err.Error(), appTitle, mbOK|mbIconError)
			os.Exit(1)
		}
		logf("安装系统根证书完成")
		return
	}
	if len(os.Args) >= 3 && os.Args[1] == "--remove-cert" {
		logf("模式: --remove-cert %s", os.Args[2])
		if err := applyRemoveMachineCert(os.Args[2]); err != nil {
			logf("删除系统根证书失败: %v", err)
			messageBox(err.Error(), appTitle, mbOK|mbIconError)
			os.Exit(1)
		}
		logf("删除系统根证书完成")
		return
	}
	if len(os.Args) >= 4 && os.Args[1] == "--apply-session" {
		logf("模式: --apply-session %s", os.Args[2])
		if err := applyGameSessionFile(os.Args[2], os.Args[3]); err != nil {
			logf("写入游戏 Session.dat 失败: %v", err)
			os.Exit(1)
		}
		logf("写入游戏 Session.dat 完成")
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "--restore-hosts" {
		logf("模式: --restore-hosts")
		if err := applyRestoreHosts(); err != nil {
			logf("还原 hosts 失败: %v", err)
			messageBox(err.Error(), "RF4 一键还原", mbOK|mbIconError)
			os.Exit(1)
		}
		logf("还原 hosts 完成")
		return
	}

	// 福袋池塘客户端补丁：--pond-install / --pond-verify / --pond-restore。
	for _, action := range []string{"install", "verify", "restore"} {
		for _, arg := range os.Args[1:] {
			if arg == "--pond-"+action {
				logf("模式: --pond-%s", action)
				runPondAction(action)
				return
			}
		}
	}

	// --restore / --restore-hosts 是提权与脚本入口。
	restoreMode := false
	for _, arg := range os.Args[1:] {
		if arg == "--restore" {
			restoreMode = true
		}
	}
	if restoreMode {
		logf("模式: --restore")
		runRestore()
		logf("还原流程结束")
		return
	}

	dryRun := false
	for _, arg := range os.Args[1:] {
		if arg == "--dry-run" {
			dryRun = true
		}
	}
	if dryRun {
		logf("模式: --dry-run")
	}

	overrides, err := parseRuntimeOverrides(os.Args[1:])
	if err != nil {
		logf("运行时配置参数无效: %v", err)
		messageBox(err.Error(), appTitle, mbOK|mbIconError)
		return
	}

	// 先自检 join.json；损坏时恢复内置引导配置，再由运行时解析器决定最终来源。
	basePath := configPath()
	logf("配置文件=%s", basePath)
	var steps []preflightStep
	if step := ensureConfigFile(basePath); step != nil {
		logStep(*step)
		steps = append(steps, *step)
	}
	localCfg, localCfgPath := loadConfig()
	prevSys := primaryLanguageSubtag(localCfg.SystemLanguage)
	curSys := systemPrimaryLanguage()
	if reconcileStartupLanguage(&localCfg, curSys) {
		logf("检测到 Windows 系统语言变化（%s → %s），启动语言自动切换为当前 Windows 语言", prevSys, curSys)
		if _, err := os.Stat(localCfgPath); err == nil {
			if err := saveConfig(localCfgPath, localCfg); err != nil {
				logf("保存自动切换后的语言配置失败: %v", err)
			}
		}
	}
	lang := resolveJoinLanguage(overrides.Language, joinLanguageFromEnv(), localCfg.Language)
	setJoinLanguage(lang)
	resolver := newRuntimeResolver()
	if !dryRun {
		return
	}
	resolved, err := resolver.resolve(localCfg, overrides, false)
	if err != nil {
		logf("运行时配置解析失败: %v", err)
		return
	}
	cfg := resolved.Config
	logRuntimeConfig(resolved)
	host, port := cfg.Host, cfg.Port
	logf("服务器: %s:%d", host, port)
	started := time.Now()
	plan, err := planConnection(host, port)
	if err != nil {
		logf("解析服务器地址失败: %v", err)
		messageBox(err.Error(), appTitle, mbOK|mbIconError)
		return
	}
	logf("服务器地址=%s 本机=%v 反代=%v（解析用时 %dms）", plan.IP, plan.Local, plan.UseProxy, time.Since(started).Milliseconds())
	// 客户端登录固定走 HTTPS 443：仅非 443 目标把 hosts 指向本机并由转发器转发。
	hostsIP := plan.HostsIP
	logf("hosts 目标=%s", hostsIP)
	game := cfg.GamePath
	if !quickIsGameExe(game) {
		started = time.Now()
		game = findGame()
		logf("自动查找游戏=%q（用时 %dms）", game, time.Since(started).Milliseconds())
	}
	for _, s := range steps {
		fmt.Printf("step=%s title=%s note=%s\n", s.State, s.Title, s.Note)
	}
	hostsOK, notes := inspectHostsFile(hostsIP)
	certState := "ok"
	if _, certErr := configCertificate(cfg); certErr != nil {
		certState = "error: " + certErr.Error()
	}
	s := resolved.Sources
	fmt.Printf("config_source host=%s port=%s region=%s cert=%s\n", s.Host, s.Port, s.Region, s.Cert)
	fmt.Printf("config_bootstrap source=%s key_source=%s url=%s key_id=%s\n", s.Bootstrap, s.Key, s.RemoteURL, s.KeyID)
	if s.Warning != "" {
		fmt.Printf("config_warning=%s\n", s.Warning)
	}
	fmt.Printf("hosts_ok=%v hosts_notes=%s\n", hostsOK, strings.Join(notes, "; "))
	fmt.Printf("cert=%s cert_state=%s game=%s region=%s\n", cfg.Cert, certState, game, cfg.Region)
	if step, err := checkClientDLL(game, false); err != nil {
		fmt.Printf("client_dll_error=%v\n", err)
	} else if step != nil {
		fmt.Printf("client_dll=%s note=%s\n", step.State, step.Note)
	} else {
		fmt.Printf("client_dll=ok\n")
	}
	if step, plans, err := applyPondPatch(exeDir(), filepath.Dir(game), false); err != nil {
		fmt.Printf("client_pond_error=%v\n", err)
	} else if step != nil {
		fmt.Printf("client_pond=%s pending=%s\n", step.State, step.Note)
	} else if len(plans) == 0 {
		fmt.Printf("client_pond=absent\n")
	} else {
		fmt.Printf("client_pond=ok\n")
	}
	exe := exeDir()
	if m, ok := loadModManifest(filepath.Join(exe, modManifestFile)); ok {
		for _, entry := range m.Mods {
			if entry.LegacyInject {
				fmt.Printf("mod=%q state=unsupported_legacy_injection\n", entry.Name)
			}
		}
		if step, plans, err := applyMods(exe, filepath.Dir(game), m, false); err != nil {
			fmt.Printf("client_mods_error=%v\n", err)
		} else {
			if step != nil {
				fmt.Printf("client_mods=%s pending=%s\n", step.State, step.Note)
			} else {
				fmt.Printf("client_mods=ok\n")
			}
			for _, p := range plans {
				state := "pending"
				if p.UpToDate {
					state = "ok"
				}
				fmt.Printf("mod=%s state=%s dst=%s\n", p.Entry.Name, state, p.Entry.Dst)
			}
		}
	}
	logf("dry-run 结束")
}

type launchRequest struct {
	Locale           launchLocale
	Base             config
	ConfigPath       string
	ServerText       string
	Session          launcherSession
	IsClosed         func() bool
	EnsureLoginProxy func(plan connectionPlan, port int, certPath string) error
	OnGameExit       func(pid int, err error)
}

func launchCanceled(req launchRequest) bool {
	return req.IsClosed != nil && req.IsClosed()
}

// Only fixed status codes may cross the Hub session pipe.
func executeGameLaunch(req launchRequest) launchResult {
	var res launchResult
	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}
	cfg, status, err := launchConfig(req.Base, req.ServerText)
	if err != nil {
		return launchResult{FailureCode: status}
	}
	if steamAPI64LaunchWarning(cfg.GamePath) != "" {
		return launchResult{FailureCode: "game"}
	}
	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}
	sessionCfg := cfg
	// 首次检查在修改配置前完成，部署模组和等待提权后再确认一次。
	checkSession := func(verify func(config, launcherSession) error) bool {
		err := evaluateStartSession(req.Session, sessionCfg, cfg.Account, time.Now(), verify)
		if err == nil {
			return true
		}
		if errors.Is(err, errGatewayUnavailable) {
			logf("启动前服务器校验失败: %v", err)
			res.FailureCode = "gateway"
		} else {
			res.InvalidSession = true
		}
		return false
	}
	if !checkSession(verifyJoinSession) {
		return res
	}
	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}
	cfg.certFromLocal = false
	if err := saveConfig(req.ConfigPath, cfg); err != nil {
		return launchResult{FailureCode: "configWriteFailed"}
	}

	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}

	host, port := cfg.Host, cfg.Port
	logf("服务器: %s:%d", host, port)
	started := time.Now()
	plan, err := planConnection(host, port)
	if err != nil {
		logf("解析服务器地址失败: %v", err)
		return launchResult{FailureCode: "gateway"}
	}
	logf("服务器地址=%s 本机=%v 反代=%v（解析用时 %dms）", plan.IP, plan.Local, plan.UseProxy, time.Since(started).Milliseconds())
	hostsIP := plan.HostsIP
	logf("hosts 目标=%s", hostsIP)

	game := cfg.GamePath
	if !isGameExe(game) {
		logf("游戏可执行文件无效: %q", game)
		return launchResult{FailureCode: "game"}
	}
	alreadyRunning := gameRunning()
	if alreadyRunning {
		logf("检测到游戏已经在运行，取消重复启动")
		return launchResult{FailureCode: "busy"}
	}

	if err := materializeRuntimeCertificate(&cfg); err != nil {
		logf("准备运行时证书失败: %v", err)
		return launchResult{FailureCode: "certificateInvalid"}
	}

	started = time.Now()
	certStep, err := ensureCertFile(cfg.Cert)
	if err != nil {
		logf("校验证书失败: %v", err)
		return launchResult{FailureCode: "certificateInvalid"}
	}
	logStep(*certStep)
	certTrusted := false
	if thumb, tErr := certThumbprint(cfg.Cert); tErr == nil && certInStore(thumb) {
		certTrusted = true
	}
	if !certTrusted {
		if err := ensureCert(cfg.Cert); err != nil {
			logf("安装证书失败: %v", err)
			return launchResult{FailureCode: "certificateFailed"}
		}
	}
	logf("证书检查/安装完成（用时 %dms）", time.Since(started).Milliseconds())

	hostsOK, notes := inspectHostsFile(hostsIP)
	logf("hosts 检查: ok=%v %s", hostsOK, strings.Join(notes, "; "))
	if !hostsOK {
		started = time.Now()
		logf("需要提高权限写入 hosts: %s", hostsIP)
		if err := runElevated(hostsIP); err != nil {
			logf("写入 hosts 失败: %v", err)
			res.FailureCode = "hostsFailed"
			if errors.Is(err, errConnectionChanged) {
				res.FailureCode = "hostsConflict"
			}
			return res
		}
		logf("hosts 提权写入返回（用时 %dms）", time.Since(started).Milliseconds())
		hostsOK, notes = verifyHostsWithRetry(hostsIP)
		logf("hosts 写入后校验: ok=%v %s", hostsOK, strings.Join(notes, "; "))
		if !hostsOK {
			return launchResult{FailureCode: "hostsFailed"}
		}
		logStep(preflightStep{
			Title: "hosts 已被替换，已自动还原为标准映射",
			Note:  plan.IP + " → api.rf4game.ru / api.rf4game.com",
			State: "repaired",
		})
	} else {
		logStep(preflightStep{
			Title: "hosts 映射正确",
			Note:  hostsIP + " → api.rf4game.ru / api.rf4game.com",
			State: "ok",
		})
	}
	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}

	// 第三方登录器会把 GameAssembly.dll 换成需要其本地服务的补丁版，
	// 直接启动会导致登录「游戏服务器未响应」，这里先还原原始客户端。
	started = time.Now()
	dllStep, err := checkClientDLL(game, true)
	if err != nil {
		logf("客户端 DLL 自检失败: %v", err)
		return launchResult{FailureCode: "dllFailed"}
	}
	if dllStep != nil {
		logStep(*dllStep)
	}
	logf("客户端 DLL 检查完成（用时 %dms）", time.Since(started).Milliseconds())

	// 福袋池塘补丁：native 模式需要它才能显示袋子并开袋。清单缺失时跳过，
	// 安装失败只记日志，不阻断游戏启动。
	if pondStep, pondPlans, pondErr := applyPondPatch(exeDir(), filepath.Dir(game), true); pondErr != nil {
		logf("安装福袋客户端补丁失败（不阻断启动）: %v", pondErr)
	} else if pondStep != nil {
		logStep(*pondStep)
	} else if len(pondPlans) > 0 {
		logf("福袋客户端补丁已是最新")
	}

	// 按可选清单部署模组与内容包；清单缺失时等同于没有该功能。
	if m, ok := loadModManifest(filepath.Join(exeDir(), modManifestFile)); ok {
		started = time.Now()
		logf("加载模组清单: %d 项", len(m.Mods))
		modStep, _, err := applyMods(exeDir(), filepath.Dir(game), m, true)
		if err != nil {
			logf("部署模组失败: %v", err)
			return launchResult{FailureCode: "modsFailed"}
		}
		if modStep != nil {
			logStep(*modStep)
		}
		logf("模组部署完成（用时 %dms）", time.Since(started).Milliseconds())
	} else {
		logf("没有模组清单，跳过模组部署")
	}
	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}

	if req.EnsureLoginProxy != nil {
		started = time.Now()
		if err := req.EnsureLoginProxy(plan, port, cfg.Cert); err != nil {
			logf("启动登录代理失败: %v", err)
			return launchResult{FailureCode: "proxyFailed"}
		}
		if plan.UseProxy {
			logf("登录代理已就绪 127.0.0.1:443 → %s:%d（用时 %dms）", plan.ProxyHost, port, time.Since(started).Milliseconds())
		}
	}
	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}

	// 补丁和模组部署可能改变游戏目录，写入会话前再检查一次。
	if steamAPI64LaunchWarning(game) != "" {
		return launchResult{FailureCode: "game"}
	}
	if !checkSession(req.Locale.verify) {
		return res
	}
	// 仅在最终启动检查同步游戏地区，不把其他账号的偏好写入本机公共配置。
	if req.Locale.resolved != "" {
		cfg.Region = req.Locale.resolved
		cfg.regionFromLocal = false
	}
	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}
	if err := writeGameSession(cfg.Region, req.Session, time.Now()); err != nil {
		logf("写入游戏登录会话失败: %v", err)
		return launchResult{FailureCode: "sessionWriteFailed"}
	}
	logf("游戏免登录会话已写入")
	if launchCanceled(req) {
		return launchResult{FailureCode: "canceled"}
	}

	logf("启动前游戏运行状态: already_running=false")
	started = time.Now()
	logf("启动游戏: %s -region %s", game, cfg.Region)
	cmd, err := launchGame(game, cfg.Region)
	if err != nil {
		logf("启动游戏失败: %v", err)
		return launchResult{FailureCode: "processFailed"}
	}
	pid := cmd.Process.Pid
	logf("游戏已启动 pid=%d（用时 %dms）", pid, time.Since(started).Milliseconds())
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()
	exited, exitCode, handoff := monitorGameStartup(cmd, waitCh, 3*time.Second, gameRunning)
	switch {
	case exited && handoff:
		logf("原游戏进程 pid=%d 已由新进程接管运行（exit=%d）", pid, exitCode)
		go func() {
			for gameRunning() {
				time.Sleep(time.Second)
			}
			if req.OnGameExit != nil {
				req.OnGameExit(pid, nil)
			}
		}()
		return launchResult{Launched: true}
	case exited:
		pLogPath, pLogTail := readRecentUnityPlayerLog(os.Getenv("USERPROFILE"), started, 10)
		hint := formatGameExitHint(game, exitCode, alreadyRunning, pLogPath, pLogTail)
		logf("游戏进程启动后立即退出: pid=%d exit=%d (0x%X)\n%s", pid, exitCode, uint32(exitCode), hint)
		return launchResult{FailureCode: "earlyExit"}
	default:
		logf("游戏进程运行正常（pid=%d，3 秒内未退出）", pid)
		go func() {
			waitErr := <-waitCh
			logf("游戏进程已退出 pid=%d: %v", pid, waitErr)
			if req.OnGameExit != nil {
				req.OnGameExit(pid, waitErr)
			}
		}()
		return launchResult{Launched: true}
	}
}
