// Package probe 负责端口/URL/健康的"观测式"发现，是日志解析之外的兜底与确认。
//
// 报告建议的三段式：
//  1. 日志正则抽 URL（logbus 已实现，probe 复用 ExtractURLs）。
//  2. 端口观测：启动前后监听端口差异（本包 snapshot 对比）。
//  3. HTTP/HTTPS 健康检查：候选 URL GET / / /health，分析状态码/标题。
package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ----- 端口快照 -----

// PortListener 描述一个监听端口。
type PortListener struct {
	Port int    `json:"port"`
	Addr string `json:"addr"` // 监听地址，如 0.0.0.0:3000
	PID  int    `json:"pid"`  // 拥有该端口的进程（尽力获取）
}

// SnapshotListeners 获取当前所有 TCP 监听端口。
// Windows 使用系统 TCP 监听表，无法读取时退回 netstat。
func SnapshotListeners() []PortListener { return snapshotListenersOS() }

// LocalListener reports whether a listener can receive loopback traffic.
// A LAN-only address on the same port is not a match for a local URL.
func LocalListener(p PortListener) bool {
	if p.Addr == "" {
		return true // Older observations have no address; keep all possible owners.
	}
	host, _, err := net.SplitHostPort(p.Addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip.IsLoopback() || ip.IsUnspecified()
}

// LocalPortOwned rejects mixed owners. A localhost URL can select either
// loopback family and a wildcard listener may also accept dual-stack requests.
func LocalPortOwned(listeners []PortListener, port int, owns func(int) bool) bool {
	found := false
	for _, p := range listeners {
		if p.Port != port || !LocalListener(p) {
			continue
		}
		if !owns(p.PID) {
			return false
		}
		found = true
	}
	return found
}

// DiffListeners 返回 after 中有而 before 中没有的端口（新增监听）。
// 用于"启动前快照 -> 启动后快照 -> 看本进程树新开了哪些端口"。
func DiffListeners(before, after []PortListener) []PortListener {
	have := map[int]bool{}
	for _, p := range before {
		have[p.Port] = true
	}
	var out []PortListener
	for _, p := range after {
		if !have[p.Port] {
			out = append(out, p)
		}
	}
	return out
}

// FilterByPID 只保留指定 PID 集合拥有的端口。
func FilterByPID(list []PortListener, pids map[int]bool) []PortListener {
	var out []PortListener
	for _, p := range list {
		if pids[p.PID] {
			out = append(out, p)
		}
	}
	return out
}

// ----- HTTP 健康检查 -----

// HealthResult 健康检查结果。
type HealthResult struct {
	URL         string `json:"url"`
	StatusCode  int    `json:"statusCode"`
	Reachable   bool   `json:"reachable"`
	Title       string `json:"title"`
	Server      string `json:"server"`
	PoweredBy   string `json:"poweredBy"`       // X-Powered-By 头(Express/FastAPI/Next 等)
	ContentType string `json:"contentType"`     // Content-Type 头(供角色识别)
	Body        string `json:"-"`               // 仅供本地角色识别，不对外返回
	Error       string `json:"error,omitempty"` // Stable diagnostic code, never raw network errors.
}

var httpClient = &http.Client{Timeout: 3 * time.Second}

// CheckHealth 对候选 URL 做健康检查。
// 路径优先级：原 URL -> /health -> /api/health -> /。
// 第一个返回 2xx/3xx 的即视为可达。
// CheckURL probes exactly the configured readiness endpoint, without fallback.
func CheckURL(ctx context.Context, url string) *HealthResult { return probeURL(ctx, url) }

func CheckHealth(ctx context.Context, baseURL string) *HealthResult {
	candidates := healthPaths(baseURL)
	var failure *HealthResult
	onlyMissingRoutes := len(candidates) > 0
	for _, u := range candidates {
		if r := probeURL(ctx, u); r != nil {
			if r.Reachable {
				// A working homepage cannot cancel an explicit health endpoint's
				// server error (e.g. /api/health=503 while / still renders HTML).
				if failure != nil && failure.StatusCode >= 500 {
					return failure
				}
				return r
			}
			// Keep a concrete server failure rather than replacing it with a
			// missing fallback route or a later exhausted context.
			if failure == nil || failurePriority(r) > failurePriority(failure) {
				failure = r
			}
			onlyMissingRoutes = onlyMissingRoutes && missingRoute(r)
		}
	}
	// WXT serves extension entrypoints rather than a web homepage. Its Vite
	// client is a verifiable readiness endpoint even when all normal routes
	// are absent. Never hide a real 5xx, authorization or network failure.
	if onlyMissingRoutes {
		if r := checkViteClient(ctx, baseURL); r != nil {
			if r.Reachable || failure == nil || failurePriority(r) > failurePriority(failure) {
				return r
			}
		}
	}
	if failure != nil {
		return failure
	}
	return &HealthResult{URL: baseURL}
}

func failurePriority(r *HealthResult) int {
	if r.StatusCode >= 500 {
		return 4
	}
	if r.StatusCode > 0 && r.StatusCode != 404 && r.StatusCode != 405 {
		return 3
	}
	if r.StatusCode > 0 {
		return 2
	}
	return 1
}

// CheckRoot 固定探测服务根路径，仅用于角色识别，避免把代理的健康端点误当成服务本身。
func CheckRoot(ctx context.Context, baseURL string) *HealthResult {
	return probeURL(ctx, strings.TrimRight(baseURL, "/")+"/")
}

// CheckRole inspects the service itself, not a potentially proxied /health.
// Extension-only Vite servers can be identified by their actual dev client.
func CheckRole(ctx context.Context, baseURL string) *HealthResult {
	r := CheckRoot(ctx, baseURL)
	if missingRoute(r) {
		if client := checkViteClient(ctx, baseURL); client != nil && client.Reachable {
			return client
		}
	}
	return r
}

func missingRoute(r *HealthResult) bool {
	return r != nil && (r.StatusCode == http.StatusNotFound || r.StatusCode == http.StatusMethodNotAllowed)
}

func checkViteClient(ctx context.Context, baseURL string) *HealthResult {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil
	}
	ip := net.ParseIP(u.Hostname())
	if !strings.EqualFold(u.Hostname(), "localhost") && (ip == nil || !ip.IsLoopback()) {
		return nil
	}
	u.Path = "/@vite/client"
	r := probeURL(ctx, u.String())
	if r.Reachable && (r.StatusCode != http.StatusOK || !isViteClient(r.ContentType, r.Body)) {
		r.Reachable = false
		r.Error = "unrecognized_dev_endpoint"
	}
	return r
}

func healthPaths(base string) []string {
	base = strings.TrimRight(base, "/")
	// 探测顺序：优先专用健康端点（更可靠，/ 常返回 404/重定向），最后才试 /
	var out []string
	out = append(out, base+"/health", base+"/api/health", base+"/healthz")
	// 若 base 已带 path（非根），也单独试一次
	if u, err := url.Parse(base); err == nil && u.Path != "" && u.Path != "/" {
		out = append(out, base)
	}
	out = append(out, base+"/")
	return out
}

func probeURL(ctx context.Context, u string) *HealthResult {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return &HealthResult{URL: u, Error: "invalid_url"}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		code := "connection_failed"
		var netErr net.Error
		// Windows sockets use WSAECONNREFUSED (10061), not the compatibility
		// ECONNREFUSED constant. Match the errno, not localized error text.
		if errors.Is(err, syscall.ECONNREFUSED) || (runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10061))) {
			code = "connection_refused"
		} else if errors.As(err, &netErr) && netErr.Timeout() {
			code = "timeout"
		}
		return &HealthResult{URL: u, Error: code}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	r := &HealthResult{
		URL:         u,
		StatusCode:  resp.StatusCode,
		Reachable:   resp.StatusCode >= 200 && resp.StatusCode < 400,
		Server:      resp.Header.Get("Server"),
		PoweredBy:   resp.Header.Get("X-Powered-By"),
		ContentType: resp.Header.Get("Content-Type"),
		Title:       extractTitle(string(body)),
		Body:        string(body),
	}
	return r
}

// extractTitle 从 HTML 抽 <title>（粗匹配）。
func extractTitle(html string) string {
	lower := strings.ToLower(html)
	start := strings.Index(lower, "<title")
	if start < 0 {
		return ""
	}
	rest := html[start:]
	gt := strings.Index(rest, ">")
	if gt < 0 {
		return ""
	}
	rest = rest[gt+1:]
	end := strings.Index(strings.ToLower(rest), "</title>")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

// ConfirmReachable 对一组候选 URL 做探测，返回第一个可达的 URL（用于"确认"日志里发现的 URL 真的可打开）。
func ConfirmReachable(ctx context.Context, urls []string, timeout time.Duration) (string, *HealthResult) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, u := range urls {
		if r := CheckHealth(cctx, u); r != nil && r.Reachable {
			return u, r
		}
	}
	return "", nil
}

// JoinHostPort 工具：把 host 与 port 拼成 URL（默认 http）。
func JoinHostPort(host string, port int) string {
	return fmt.Sprintf("http://%s", net.JoinHostPort(host, strconv.Itoa(port)))
}
