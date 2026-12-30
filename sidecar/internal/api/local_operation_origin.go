package api

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Never take a trusted port from the Host header or a request parameter.
func (s *Server) trustedOrigin(r *http.Request) bool {
	if len(r.Header.Values("Origin")) > 1 {
		return false
	}
	origin := r.Header.Get("Origin")
	switch origin {
	case "":
		return r.Header.Get("Sec-Fetch-Site") == "" // Native desktop and CLI requests.
	case "tauri://localhost", "http://tauri.localhost", "https://tauri.localhost":
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || origin != u.Scheme+"://"+u.Host || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		return false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 || u.Port() != strconv.Itoa(port) {
		return false
	}
	if origin == os.Getenv("LAUNCHER_UI_ORIGIN") {
		return true
	}
	return u.Scheme == "http" && (port == 17656 || port == 1420 || port == 1421 || port == s.portBackendPort)
}

// Direct navigation and embedded project logos can lack an Origin header.
// These reads receive no CORS grant and cannot authorize local operations.
func isPassiveRead(r *http.Request) bool {
	if len(r.Header.Values("Origin")) != 0 || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	}
	return strings.HasPrefix(r.URL.Path, "/api/apps/") && strings.HasSuffix(r.URL.Path, "/icon")
}

// Local commands and local files additionally require a loopback peer.
func (s *Server) allowLocalOperation(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && net.ParseIP(host).IsLoopback() && s.trustedOrigin(r) {
		return true
	}
	w.Header().Del("Access-Control-Allow-Origin")
	writeError(w, http.StatusForbidden, "只允许从 RunDock 本机界面执行此操作")
	return false
}
