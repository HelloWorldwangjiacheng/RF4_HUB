package main

// 启动前置自检：确保 join.json、证书与 hosts 处于可用状态。
//
// 内置引导/兜底值由 tools/package-join.ps1 通过 -ldflags -X 注入；join.json
// 损坏时先恢复这些值，运行时仍优先使用命令行、环境变量和签名远程配置。

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var (
	packagedHost          = "127.0.0.1"
	packagedPort          = "443"
	packagedRegion        = ""
	packagedCertB64       = ""
	packagedConfigURL     = ""
	packagedJoinPublicKey = ""
	packagedGamePathB64   = ""
)

const (
	rf4HostRU  = "api.rf4game.ru"
	rf4HostCOM = "api.rf4game.com"
)

var (
	virtualLANRadminCIDR  = mustCIDR("26.0.0.0/8")    // Radmin VPN（蓝灯/虚拟局域网常用 26 段）
	virtualLANHamachiCIDR = mustCIDR("25.0.0.0/8")    // Hamachi 等虚拟局域网
	virtualLANCGNATCIDR   = mustCIDR("100.64.0.0/10") // Tailscale / ZeroTier / 蒲公英 / EasyTier 等常见组网段
	virtualLANTUNCIDR     = mustCIDR("198.18.0.0/15") // 虚拟网卡 / TUN 隧道网段
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// classifyLANNetwork 判断 IP 是否属于本机、传统内网或主流虚拟局域网组网段，并返回可读网段名称。
func classifyLANNetwork(ip net.IP) (bool, string) {
	if ip == nil {
		return false, ""
	}
	if ip.IsLoopback() {
		return true, "本机回环"
	}
	if ip.IsPrivate() {
		return true, "局域网内网"
	}
	if ip.IsLinkLocalUnicast() {
		return true, "链路本地局域网"
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case virtualLANRadminCIDR.Contains(v4):
			return true, "虚拟局域网 (Radmin / 26段)"
		case virtualLANHamachiCIDR.Contains(v4):
			return true, "虚拟局域网 (Hamachi / 25段)"
		case virtualLANCGNATCIDR.Contains(v4):
			return true, "虚拟局域网 (Tailscale / 蒲公英 / EasyTier)"
		case virtualLANTUNCIDR.Contains(v4):
			return true, "虚拟局域网 (TUN / 虚拟网卡)"
		}
	}
	return false, ""
}

// isAllowedLocalOrLANIP 报告地址是否属于本机、内网或常见虚拟局域网（如 26.x / 100.64.x）。
//
// 仅用于「本地/局域网」与连接诊断展示（见 detectConnMode），不拒绝公网或自定义端口。
func isAllowedLocalOrLANIP(ip net.IP) bool {
	ok, _ := classifyLANNetwork(ip)
	return ok
}

// validateLocalOrLANHost 只校验地址非空。
//
// 历史实现拒绝公网 IP 与公网域名（errPublicHostMsg），现已按需求移除该限制：
// 服务器地址可以指向任意可达主机。函数与调用点保留，避免把「无门禁」和
// 「忘记调用校验」在调用方混淆；地址合法性由后续解析与连接失败反馈。
func validateLocalOrLANHost(host string) error {
	if strings.Trim(host, " []") == "" {
		return fmt.Errorf("服务器地址为空")
	}
	return nil
}

// validateLocalOrLANResolvedIP 不再对解析结果做公网/内网门禁。
//
// 保留函数是为了让调用点继续表达「解析结果已确认」这一语义；IPv4/IPv6
// 都可连接，私网优先由 planConnection 的本地地址探测处理，而不是拒绝。
func validateLocalOrLANResolvedIP(host string, ip net.IP) error {
	if ip == nil {
		return fmt.Errorf("%s 无法解析为 IP 地址", host)
	}
	return nil
}

type preflightStep struct {
	Title string
	Note  string
	State string // ok / repaired / warn
}

// connectionPlan 决定游戏固定 443 登录是直连目标，还是经本机 443 反代。
type connectionPlan struct {
	IP        string
	Local     bool
	UseProxy  bool
	HostsIP   string
	ProxyHost string
}

func resolveHostIP(host string) (net.IP, error) {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return nil, fmt.Errorf("服务器地址为空")
	}
	if os.Getenv("RF4_HUB_LOCAL_ONLY") == "1" {
		ip := net.ParseIP(host)
		if ip == nil || !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			return nil, fmt.Errorf("仅使用本地资源时，请填写本机或局域网 IP 地址")
		}
		return ip, nil
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip, nil
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return nil, fmt.Errorf("解析服务器地址失败: %w", err)
	}
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			return v4, nil
		}
	}
	if len(ips) > 0 {
		return ips[0], nil
	}
	return nil, fmt.Errorf("服务器地址没有 IP 记录: %s", host)
}

func localInterfaceIPs() []net.IP {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	out := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		ip, _, err := net.ParseCIDR(addr.String())
		if err == nil {
			out = append(out, ip)
		}
	}
	return out
}

func connectionPlanForIP(ip net.IP, port int, localIPs []net.IP) connectionPlan {
	local := ip.IsLoopback()
	for _, localIP := range localIPs {
		if ip.Equal(localIP) {
			local = true
			break
		}
	}
	useProxy := port != 443
	plan := connectionPlan{IP: ip.String(), Local: local, UseProxy: useProxy, HostsIP: ip.String()}
	if useProxy {
		plan.HostsIP = "127.0.0.1"
		plan.ProxyHost = ip.String()
	}
	return plan
}

func planConnection(host string, port int) (connectionPlan, error) {
	if err := validateLocalOrLANHost(host); err != nil {
		return connectionPlan{}, err
	}
	ip, err := resolveHostIP(host)
	if err != nil {
		return connectionPlan{}, err
	}
	if err := validateLocalOrLANResolvedIP(host, ip); err != nil {
		return connectionPlan{}, err
	}
	return connectionPlanForIP(ip, port, localInterfaceIPs()), nil
}

// 只填 IP 时按发行包的网关端口连接。运行时 cfg.Port 可能来自上一个房主。
func joinInputPort() int {
	if p, err := strconv.Atoi(strings.TrimSpace(packagedPort)); err == nil && p >= 1 && p <= 65535 {
		return p
	}
	return 443
}

func packagedDefaults() config {
	port := joinInputPort()
	region := strings.ToUpper(strings.TrimSpace(packagedRegion))
	if len(region) != 2 {
		region = systemGameRegion()
	}
	host := strings.TrimSpace(packagedHost)
	if host == "" {
		host = "127.0.0.1"
	}
	var gamePath string
	if raw := strings.TrimSpace(packagedGamePathB64); raw != "" {
		if b, err := base64.StdEncoding.DecodeString(raw); err == nil {
			gamePath = strings.TrimSpace(string(b))
		}
	}
	return config{
		Host:      host,
		Port:      port,
		ConfigURL: strings.TrimSpace(packagedConfigURL),
		ConfigKey: strings.TrimSpace(packagedJoinPublicKey),
		Cert:      filepath.Join(exeDir(), "server.crt"),
		GamePath:  gamePath,
		Region:    region,
	}
}

func validateConfigContent(cfg config) string {
	if r := strings.TrimSpace(cfg.Region); r != "" && len(r) != 2 {
		return "区域代码无效: " + cfg.Region
	}
	if strings.TrimSpace(cfg.Cert) == "" {
		return "证书路径为空"
	}
	if strings.TrimSpace(cfg.Server) != "" {
		if _, _, err := parseServerOverride(cfg.Server); err != nil {
			return "服务器地址无效: " + cfg.Server
		}
	}
	return ""
}

// ensureConfigFile 校验 join.json；缺失、损坏或字段非法时用打包标准值还原。
// 返回 nil 表示文件本身无需改动。
func ensureConfigFile(path string) *preflightStep {
	var parsedOld *config
	restore := func(reason string) *preflightStep {
		cfg := packagedDefaults()
		cfg.Cert = "server.crt"
		if parsedOld != nil {
			if strings.TrimSpace(parsedOld.Theme) != "" {
				cfg.Theme = normalizeThemeID(parsedOld.Theme)
			}
			cfg.AccentColor = normalizeHexColor(parsedOld.AccentColor)
			if strings.TrimSpace(parsedOld.Language) != "" {
				cfg.Language = parsedOld.Language
			}
			if strings.TrimSpace(parsedOld.GamePath) != "" {
				cfg.GamePath = parsedOld.GamePath
			}
		}
		_ = saveConfig(path, cfg)
		return &preflightStep{
			Title: "join.json 已还原为标准配置",
			Note:  fmt.Sprintf("%s；已恢复内置引导与默认值", reason),
			State: "repaired",
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// 单文件版默认使用内置配置，不主动在 exe 同目录生成外部 join.json。
			return nil
		}
		return restore("join.json 无法读取")
	}
	text := strings.TrimPrefix(string(b), "\ufeff")
	var raw config
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return restore("join.json 格式损坏")
	}
	parsedOld = &raw
	if issue := validateConfigContent(raw); issue != "" {
		return restore(issue)
	}
	return nil
}

func readCertificate(path string) (*x509.Certificate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("不是有效的 PEM 证书")
	}
	return x509.ParseCertificate(block.Bytes)
}

// ensureCertFile 校验运行时解析器已准备好的证书文件；回退与缓存由 runtime_config.go 负责。
func ensureCertFile(path string) (*preflightStep, error) {
	cert, err := readCertificate(path)
	if err != nil {
		return nil, fmt.Errorf("证书不可用（%v）；请检查远程配置或内置证书", err)
	}
	if time.Now().After(cert.NotAfter) {
		return nil, fmt.Errorf("证书已过期（%s），请检查远程配置或重新签发服务端证书", cert.NotAfter.Format("2006-01-02"))
	}
	return &preflightStep{
		Title: "证书有效",
		Note:  fmt.Sprintf("到期 %s", cert.NotAfter.Format("2006-01-02")),
		State: "ok",
	}, nil
}

// inspectHosts 检查 hosts 文本里的 RF4 映射是否全部指向期望 IP，且无重复/冲突。
func inspectHosts(text, wantIP string) (ok bool, notes []string) {
	entries := map[string][]string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || net.ParseIP(fields[0]) == nil {
			continue
		}
		for _, host := range fields[1:] {
			h := strings.ToLower(host)
			if h == rf4HostRU || h == rf4HostCOM {
				entries[h] = append(entries[h], fields[0])
			}
		}
	}
	for _, host := range []string{rf4HostRU, rf4HostCOM} {
		ips := entries[host]
		switch {
		case len(ips) == 0:
			notes = append(notes, "缺少 "+host)
		case len(ips) > 1:
			notes = append(notes, fmt.Sprintf("%s 存在 %d 条重复映射（%s）", host, len(ips), strings.Join(ips, ", ")))
		case ips[0] != wantIP:
			notes = append(notes, fmt.Sprintf("%s 指向 %s，应为 %s", host, ips[0], wantIP))
		}
	}
	return len(notes) == 0, notes
}

func inspectHostsFile(wantIP string) (bool, []string) {
	b, err := os.ReadFile(hostsPath())
	if err != nil {
		return false, []string{"hosts 文件无法读取"}
	}
	return inspectHosts(string(b), wantIP)
}

// verifyHostsWithRetry 在提权写入后短暂重试，等待 hosts 落盘完成再判定。
func verifyHostsWithRetry(wantIP string) (bool, []string) {
	var notes []string
	for i := 0; i < 20; i++ {
		ok, n := inspectHostsFile(wantIP)
		if ok {
			return true, nil
		}
		notes = n
		time.Sleep(100 * time.Millisecond)
	}
	return false, notes
}
