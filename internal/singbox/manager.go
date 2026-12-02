package singbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Valden92/routebox/internal/config"
	"github.com/Valden92/routebox/internal/network"
	"github.com/Valden92/routebox/internal/routing"
	"github.com/Valden92/routebox/internal/subscription"
)

type Manager struct {
	// Serialize replacement with the entire previous stop, including route cleanup.
	lifecycleMu sync.Mutex
	mu          sync.Mutex
	cmd         *exec.Cmd
	running     bool
	lastError   string
	cfgPath     string
	binPath     string
	logPath     string
	waitDone    chan struct{}
	// probeMode — пробный инстанс без TUN (автовыбор узла): не требует setcap
	// и не делает recover маршрутов (иначе снесёт основной туннель).
	probeMode bool
}

const ClashAPIAddr = "127.0.0.1:47893"
const PersonalProbeProxyURL = "http://127.0.0.1:47894"

// personalProbePort — mixed-inbound для probe-запросов (UI probe и автовыбор).
// Legacy default for standalone config generation; the daemon supplies a port lease.
const personalProbePort = 47894

// TUN perf: system stack + ниже MTU под OpenVPN overhead; auto_redirect на Linux.
const (
	tunStack = "system"
	tunMTU   = 1400
)

func NewManager(binPath, cfgPath string) *Manager {
	logPath := filepath.Join(filepath.Dir(cfgPath), "sing-box.log")
	return &Manager{binPath: binPath, cfgPath: cfgPath, logPath: logPath}
}

// SetProbeMode помечает инстанс как пробный (автовыбор узла): без TUN и recover.
func (m *Manager) SetProbeMode() {
	m.probeMode = true
}

func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.aliveLocked()
}

func (m *Manager) LastError() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.aliveLocked() {
		return ""
	}
	if m.lastError == "" {
		return ""
	}
	return resolveErrorMessage(m.lastError, tailLogFatal(m.logPath))
}

func (m *Manager) aliveLocked() bool {
	if !m.running {
		return false
	}
	if m.cmd == nil || m.cmd.Process == nil {
		return false
	}
	// exec.Cmd.Wait writes ProcessState outside this mutex. Only the matching
	// wait callback publishes exit state; reading ProcessState here races Wait.
	return true
}

func (m *Manager) Start(ctx context.Context) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.start()
}

// lifecycleMu is held through startup and any cleanup after an early failure.
func (m *Manager) start() error {
	m.mu.Lock()
	if m.aliveLocked() {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()
	bin := ResolveBin(m.binPath)
	if _, err := os.Stat(bin); err != nil {
		return fmt.Errorf("sing-box not found: install via scripts/install-sing-box.sh")
	}
	if err := validateConfigIfChanged(bin, m.cfgPath); err != nil {
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return err
	}
	if !m.probeMode {
		if err := RequireTUNCapability(bin); err != nil {
			return err
		}
		// Убрать залипшие ip rule/table после аварийного stop (иначе: add rule … file exists).
		CleanupStaleTUNRules()
	}
	// Не привязываем к HTTP-запросу: иначе процесс умирает после ответа API
	cmd := exec.Command(bin, "run", "-c", m.cfgPath)
	logFile, err := os.OpenFile(m.logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		cmd.Stderr = os.Stderr
	} else {
		_, _ = logFile.WriteString(fmt.Sprintf("\n--- start %s ---\n", time.Now().Format(time.RFC3339)))
		cmd.Stderr = logFile
	}
	startErr := cmd.Start()
	if logFile != nil {
		_ = logFile.Close()
	}
	if startErr != nil {
		return startErr
	}
	done := make(chan struct{})
	m.mu.Lock()
	m.cmd, m.running, m.lastError, m.waitDone = cmd, true, "", done
	m.mu.Unlock()
	go m.waitProcess(cmd, done)

	// Wait can publish a fast exit without waiting for the startup mutex.
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
	m.mu.Lock()
	alive := m.aliveLocked()
	hint := ""
	if !alive {
		hint = resolveErrorMessage(m.lastError, tailLogFatal(m.logPath))
		m.lastError = hint
	}
	m.mu.Unlock()
	if !alive {
		if !m.probeMode {
			RestoreAfterPersonalVPN()
		}
		return fmt.Errorf("sing-box не запустился: %s", hint)
	}
	return nil
}

func (m *Manager) waitProcess(cmd *exec.Cmd, done chan struct{}) {
	defer close(done)
	waitErr := cmd.Wait()
	m.mu.Lock()
	defer m.mu.Unlock()
	// A late callback belongs only to its own child and completion channel.
	if m.cmd != cmd {
		return
	}
	m.running = false
	if waitErr != nil {
		m.lastError = waitErr.Error()
	} else if cmd.ProcessState != nil && !cmd.ProcessState.Success() {
		m.lastError = fmt.Sprintf("sing-box exited: %s", cmd.ProcessState.String())
	}
	if hint := tailLogFatal(m.logPath); hint != "" {
		m.lastError = hint
	}
}

func (m *Manager) Stop() error {
	return m.stop(CleanupStaleTUNRules)
}

// stop accepts cleanup separately so lifecycle tests never change host routes.
func (m *Manager) stop(cleanup func()) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	m.mu.Lock()
	if !m.running || m.cmd == nil || m.cmd.Process == nil {
		m.mu.Unlock()
		return nil
	}
	proc := m.cmd.Process
	done := m.waitDone
	probeMode := m.probeMode
	m.mu.Unlock()

	_ = proc.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		_ = proc.Kill()
		<-done
	}
	if !probeMode {
		// Только основной маршрутизатор владеет TUN и его ip rule.
		// Probe использует mixed inbound и не должен очищать общие маршруты.
		time.Sleep(500 * time.Millisecond)
		cleanup()
	}

	m.mu.Lock()
	m.running = false
	m.cmd = nil
	m.lastError = ""
	m.mu.Unlock()
	return nil
}

func WriteConfig(path string, node subscription.Node, st config.Settings, tunName string) error {
	return WriteRouterConfig(path, &node, st, tunName)
}

func WriteRouterConfig(path string, node *subscription.Node, st config.Settings, tunName string) error {
	controller, err := NewClashController(ClashAPIAddr, nil)
	if err != nil {
		return err
	}
	defer controller.Close()
	return WriteRouterConfigWithSnapshot(path, node, st, tunName, CaptureRouterNetwork(st), controller)
}

// WriteRouterConfigWithSnapshot builds a candidate without reading live network state.
func WriteRouterConfigWithSnapshot(path string, node *subscription.Node, st config.Settings, tunName string, snapshot RouterNetworkSnapshot, controller *ClashController) error {
	clashConfig, err := controller.config()
	if err != nil {
		return err
	}
	if snapshot.SystemVPNUp && (snapshot.SystemInterface == "" || snapshot.SystemDNS == "" || snapshot.SystemInterface == DefaultTunIface || snapshot.SystemInterface == snapshot.MainInterface) {
		return fmt.Errorf("системный VPN ещё не предоставил отдельный интерфейс или DNS: дождитесь подключения и повторите применение")
	}
	// These prefixes all select the same work outbound or exclude addresses from
	// the TUN. OS/DNS enumeration order must not change the generated config.
	snapshot.WorkRoutes = slices.Clone(snapshot.WorkRoutes)
	snapshot.EndpointCIDRs = slices.Clone(snapshot.EndpointCIDRs)
	slices.Sort(snapshot.WorkRoutes)
	slices.Sort(snapshot.EndpointCIDRs)
	snapshot.WorkRoutes = slices.Compact(snapshot.WorkRoutes)
	snapshot.EndpointCIDRs = slices.Compact(snapshot.EndpointCIDRs)
	if tunName == "" {
		tunName = "tun100"
	}
	personalAvailable := st.PersonalVPN.Enabled && node != nil
	var outbound map[string]any
	var endpoint map[string]any
	if personalAvailable {
		// Фрагментация TLS ClientHello — анти-DPI (аналог tlshello в мобильных клиентах).
		out, isEndpoint, err := BuildOutbound(*node, "proxy", st.PersonalVPN.FragmentTLS())
		if err != nil {
			return err
		}
		if isEndpoint {
			endpoint = out
		} else {
			outbound = out
		}
	}
	// DNS schema 1.12+: typed servers (не legacy address).
	// Не используем server "local" — иначе systemd-resolved → 127.0.0.1:53.
	dnsServers := []map[string]any{
		dnsTLSServer("dns-direct", "1.1.1.1", "direct"),
	}
	if personalAvailable {
		dnsServers = append(dnsServers, dnsTLSServer("dns-proxy", "1.1.1.1", "proxy"))
	}
	sysUp := snapshot.SystemVPNUp
	sysIface := snapshot.SystemInterface
	dnsRules := buildDNSRules(st, personalAvailable, sysUp, snapshot.SystemDNS, &dnsServers)
	routeExclude := MergeRouteExclude(sysUp, snapshot.WorkRoutes, snapshot.EndpointCIDRs)
	tunInbound := map[string]any{
		"type":                  "tun",
		"tag":                   "tun-in",
		"interface_name":        tunName,
		"address":               []string{"172.19.0.1/30"},
		"mtu":                   tunMTU,
		"auto_route":            true,
		"strict_route":          !sysUp,
		"route_exclude_address": routeExclude,
		"stack":                 tunStack,
		// 1.14 default dns_mode=hijack → systemd-resolved (polkit-пароли) + лишние ip rule.
		// DNS уже через route hijack-dns + секцию dns.
		"dns_mode":             "disabled",
		"iproute2_table_index": 20221,
		"iproute2_rule_index":  9210,
	}
	// Linux: nftables auto_redirect быстрее tproxy и лучше уживается с Docker.
	// strict_route при auto_redirect затягивает SO_BINDTODEVICE обратно в TUN —
	// ломает direct с bind_interface (петля). Поэтому strict_route выключаем.
	if runtime.GOOS == "linux" {
		tunInbound["auto_redirect"] = true
		tunInbound["strict_route"] = false
	}
	inbounds := []map[string]any{tunInbound}
	if personalAvailable {
		inbounds = append(inbounds, map[string]any{
			"type":        "mixed",
			"tag":         "personal-probe-in",
			"listen":      "127.0.0.1",
			"listen_port": routerPersonalProbePort(snapshot),
		})
	}
	// Системный VPN: без перехвата tun0.
	if sysUp {
		tunInbound["route_address"] = []string{"0.0.0.0/1", "128.0.0.0/1"}
		tunInbound["exclude_interface"] = uniqueStrings(sysIface, "tun0", "tun1")
	}
	cfg := map[string]any{
		"log": map[string]any{"level": "warn"},
		"experimental": map[string]any{
			"clash_api": clashConfig,
		},
		"dns": map[string]any{
			"servers":        dnsServers,
			"strategy":       "ipv4_only",
			"cache_capacity": 4096,
			"rules":          dnsRules,
			"final":          "dns-direct",
		},
		"inbounds":  inbounds,
		"outbounds": buildOutbounds(outbound, snapshot),
		"route":     buildRoute(st, node, sysUp, snapshot.WorkRoutes),
	}
	if endpoint != nil {
		cfg["endpoints"] = []any{endpoint}
	}
	return writeJSON(path, cfg)
}

func dnsTLSServer(tag, server, detour string) map[string]any {
	return map[string]any{
		"type":   "tls",
		"tag":    tag,
		"server": server,
		"detour": detour,
	}
}

func dnsUDPServer(tag, server, detour string) map[string]any {
	return map[string]any{
		"type":   "udp",
		"tag":    tag,
		"server": server,
		"detour": detour,
	}
}

func uniqueStrings(vals ...string) []string {
	seen := make(map[string]struct{}, len(vals))
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func buildDirectOutbound(st config.Settings) map[string]any {
	o := map[string]any{"type": "direct", "tag": "direct"}
	iface := st.MainInterface
	if iface == "" {
		iface = network.DefaultMainIface()
	}
	if iface != "" {
		o["bind_interface"] = iface
	}
	return o
}

func buildOutbounds(proxy map[string]any, snapshot RouterNetworkSnapshot) []any {
	direct := map[string]any{"type": "direct", "tag": "direct"}
	if snapshot.MainInterface != "" {
		direct["bind_interface"] = snapshot.MainInterface
	}
	out := []any{direct}
	if proxy != nil {
		out = append(out, proxy)
	}
	if snapshot.SystemVPNUp {
		out = append(out, map[string]any{"type": "direct", "tag": "work", "bind_interface": snapshot.SystemInterface})
	}
	return out
}

func proxyBypassRules(node subscription.Node) []map[string]any {
	if node.Host == "" {
		return nil
	}
	if ip := net.ParseIP(node.Host); ip != nil {
		return []map[string]any{{
			"ip_cidr":  []string{ip.String() + "/32"},
			"outbound": "direct",
		}}
	}
	return []map[string]any{{
		"domain":   []string{node.Host},
		"outbound": "direct",
	}}
}

func buildDNSRules(st config.Settings, personalAvailable, sysUp bool, corpDNS string, dnsServers *[]map[string]any) []map[string]any {
	var rules []map[string]any
	workAvailable := sysUp && corpDNS != ""
	if workAvailable {
		*dnsServers = append(*dnsServers, dnsUDPServer("dns-work", corpDNS, "work"))
	}
	for _, rule := range compileDomainRules(st, personalAvailable, workAvailable) {
		action := map[string]any{"server": rule.dns}
		if rule.outbound == "block" {
			action = map[string]any{"action": "reject"}
		}
		rules = append(rules, domainMatchRule(rule.pattern, action))
	}
	if workAvailable {
		rules = append(rules, map[string]any{
			"domain_suffix": routing.DefaultCorpSuffixes(),
			"server":        "dns-work",
		})
	}
	rules = append(rules, map[string]any{
		"domain_suffix": []string{".ru", ".рф"},
		"server":        "dns-direct",
	})
	return rules
}

func enabledDomainRules(rules []config.DomainRule) []config.DomainRule {
	out := make([]config.DomainRule, 0, len(rules))
	for _, r := range rules {
		if r.Enabled {
			out = append(out, r)
		}
	}
	return out
}

func domainMatchRule(pattern string, base map[string]any) map[string]any {
	rule := make(map[string]any, len(base)+1)
	for k, v := range base {
		rule[k] = v
	}
	if stringsHasPrefix(pattern, "*.") {
		rule["domain_suffix"] = []string{stringsTrimPrefix(pattern, "*.")}
	} else {
		rule["domain"] = []string{pattern}
	}
	return rule
}

func buildRoute(st config.Settings, node *subscription.Node, sysUp bool, workRoutes []string) map[string]any {
	personalAvailable := st.PersonalVPN.Enabled && node != nil
	rules := []map[string]any{
		{"action": "sniff", "timeout": "1s"},
		{"protocol": "dns", "action": "hijack-dns"},
	}
	plan := compileDomainRules(st, personalAvailable, sysUp)
	for _, rule := range plan {
		if rule.outbound == "block" {
			rules = append(rules, domainMatchRule(rule.pattern, map[string]any{"action": "reject"}))
		}
	}
	for _, app := range st.AppRules {
		if app.Enabled && app.Path == config.RouteBlock && app.ProcessName != "" && !routing.ProtectedRouterProcess(app.ProcessName, st) {
			rules = append(rules, map[string]any{"process_name": []string{app.ProcessName}, "action": "reject"})
		}
	}
	rules = append(rules, map[string]any{"ip_cidr": []string{"127.0.0.0/8"}, "outbound": "direct"})
	if personalAvailable {
		rules = append(rules, map[string]any{
			"inbound":  []string{"personal-probe-in"},
			"outbound": "proxy",
		})
	}
	if node != nil {
		rules = append(rules, proxyBypassRules(*node)...)
	}
	if sysUp {
		for _, cidr := range workRoutes {
			rules = append(rules, map[string]any{
				"ip_cidr":  []string{cidr},
				"outbound": "work",
			})
		}
	}
	for _, rule := range plan {
		if rule.outbound != "block" {
			rules = append(rules, domainMatchRule(rule.pattern, map[string]any{"outbound": rule.outbound}))
		}
	}
	for _, a := range st.AppRules {
		if !a.Enabled || a.ProcessName == "" {
			continue
		}
		tag, ok := pathTagIfAvailable(a.Path, personalAvailable, sysUp)
		if !ok {
			continue
		}
		rules = append(rules, map[string]any{
			"process_name": []string{a.ProcessName},
			"outbound":     tag,
		})
	}
	rules = append(rules,
		map[string]any{"ip_is_private": true, "outbound": "direct"},
	)
	return map[string]any{
		"rules":                   rules,
		"final":                   "direct",
		"auto_detect_interface":   true,
		"default_domain_resolver": "dns-direct",
	}
}

func pathTagIfAvailable(p config.RoutePath, personalAvailable, workAvailable bool) (string, bool) {
	switch p {
	case config.RouteBlock:
		return "", false // Block is compiled as reject, never as an outbound or app route.
	case config.RouteWork:
		return "work", workAvailable
	case config.RoutePersonal:
		return "proxy", personalAvailable
	default:
		return "direct", true
	}
}

// PathTagIfAvailable — outbound tag для правила, если путь доступен.
func PathTagIfAvailable(p config.RoutePath, personalAvailable, workAvailable bool) (string, bool) {
	return pathTagIfAvailable(p, personalAvailable, workAvailable)
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}

func tailLogFatal(path string) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	lastStart := -1
	for i, line := range lines {
		if strings.Contains(line, "--- start ") {
			lastStart = i
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if lastStart >= 0 && i <= lastStart {
			break
		}
		line := strings.TrimSpace(stripANSI(lines[i]))
		if strings.Contains(line, "FATAL") || strings.Contains(line, "ERROR") {
			return parseSingBoxLogLine(line)
		}
	}
	return ""
}

func parseSingBoxLogLine(line string) string {
	line = stripANSI(line)
	for _, tag := range []string{"FATAL", "ERROR"} {
		if idx := strings.Index(line, tag); idx >= 0 {
			rest := line[idx+len(tag):]
			if j := strings.Index(rest, "[0000] "); j >= 0 {
				return strings.TrimSpace(rest[j+8:])
			}
			if j := strings.LastIndex(rest, "] "); j >= 0 {
				return strings.TrimSpace(rest[j+2:])
			}
		}
	}
	return strings.TrimSpace(line)
}

// ParseSingBoxLogLine вытаскивает текст FATAL/ERROR из строки лога sing-box.
func ParseSingBoxLogLine(line string) string {
	return parseSingBoxLogLine(line)
}

func isGenericExit(msg string) bool {
	return strings.HasPrefix(msg, "exit status ")
}

func resolveErrorMessage(raw, logHint string) string {
	msg := strings.TrimSpace(logHint)
	if msg == "" {
		msg = strings.TrimSpace(raw)
	}
	if msg == "" {
		return ""
	}
	if isGenericExit(msg) && logHint != "" {
		msg = logHint
	}
	if isGenericExit(msg) {
		return "sing-box не запустился — нажмите «Включить» снова; если сеть пропала: make recover-network"
	}
	if strings.Contains(msg, "operation not permitted") {
		return "Нет прав на TUN — выполните: make sync, затем снова «Включить»"
	}
	return msg
}

// ResolveErrorMessage нормализует ошибку старта sing-box для UI.
func ResolveErrorMessage(raw, logHint string) string {
	return resolveErrorMessage(raw, logHint)
}

func validateConfigIfChanged(bin, cfgPath string) error {
	bin = ResolveBin(bin)
	cfg, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	h := sha256.Sum256(cfg)
	key := filepath.Join(filepath.Dir(cfgPath), ".sing-box-config.sha256")
	prev, _ := os.ReadFile(key)
	if string(prev) == hex.EncodeToString(h[:]) {
		return nil
	}
	if err := ValidateConfig(bin, cfgPath); err != nil {
		return err
	}
	_ = os.WriteFile(key, []byte(hex.EncodeToString(h[:])), 0o600)
	return nil
}

func ValidateConfig(bin, cfgPath string) error {
	return ValidateConfigContext(context.Background(), bin, cfgPath)
}

// ValidateConfigContext checks syntax without starting the router. Bound a stuck checker.
func ValidateConfigContext(ctx context.Context, bin, cfgPath string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	bin = ResolveBin(bin)
	cmd := exec.CommandContext(ctx, bin, "check", "-c", cfgPath)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("проверка конфига sing-box: %w", ctx.Err())
		}
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("конфиг sing-box: %s", msg)
	}
	return nil
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func stringsHasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}

func stringsTrimPrefix(s, prefix string) string {
	if stringsHasPrefix(s, prefix) {
		return s[len(prefix):]
	}
	return s
}
