package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/launcher-sidecar/internal/logbus"
)

func TestBrowserOriginBoundary(t *testing.T) {
	t.Setenv("LAUNCHER_UI_ORIGIN", "https://localhost:22345")
	s := &Server{portBackendPort: 12345}
	handler := s.withCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for _, tc := range []struct {
		name, method, origin, site string
		status                     int
	}{
		{"native", "POST", "", "", 200},
		{"project icon", "GET", "", "cross-site", 200},
		{"browser without origin", "GET", "", "cross-site", 403},
		{"direct read", "GET", "", "none", 200},
		{"same origin read", "GET", "", "same-origin", 200},
		{"vite", "POST", "http://127.0.0.1:17656", "same-site", 200},
		{"desktop", "GET", "http://tauri.localhost", "cross-site", 200},
		{"desktop https", "GET", "https://tauri.localhost", "cross-site", 200},
		{"desktop scheme", "POST", "tauri://localhost", "cross-site", 200},
		{"bound port", "GET", "http://127.0.0.1:12345", "same-origin", 200},
		{"configured", "GET", "https://localhost:22345", "cross-site", 200},
		{"preflight", "OPTIONS", "http://localhost:1420", "same-site", 204},
		{"remote preflight", "OPTIONS", "https://external.invalid", "cross-site", 403},
		{"remote read", "GET", "https://external.invalid", "cross-site", 403},
		{"remote write", "POST", "https://external.invalid", "cross-site", 403},
		{"opaque", "POST", "null", "cross-site", 403},
		{"missing browser origin", "POST", "", "same-site", 403},
		{"unrelated project", "GET", "http://127.0.0.1:22345", "same-site", 403},
		{"multiple origins", "GET", "http://localhost:1421", "same-site", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/api/apps"
			if tc.name == "project icon" {
				path = "/api/apps/app1/icon?v=1"
			}
			req := httptest.NewRequest(tc.method, path, nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.name == "multiple origins" {
				req.Header.Add("Origin", "https://external.invalid")
			}
			req.Header.Set("Sec-Fetch-Site", tc.site)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			allow := tc.origin
			if tc.status == http.StatusForbidden {
				allow = ""
			}
			if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != allow || w.Header().Get("Vary") != "Origin" {
				t.Errorf("status %d, response headers %v", w.Code, w.Header())
			}
		})
	}
}

func TestWebSocketOriginBoundary(t *testing.T) {
	s := &Server{portBackendPort: 12345, Hub: logbus.NewHub()}
	t.Setenv("LAUNCHER_UI_ORIGIN", "")
	server := httptest.NewServer(http.HandlerFunc(s.handleWS))
	defer server.Close()
	for _, tc := range []struct {
		origin, site string
		allowed      bool
	}{
		{"", "", true},
		{"", "cross-site", false},
		{"null", "cross-site", false},
		{"http://localhost:12345", "same-origin", true},
		{"http://127.0.0.1:17656", "same-site", true},
		{"https://tauri.localhost", "cross-site", true},
		{"https://untrusted.invalid", "cross-site", false},
		{"http://127.0.0.1:12346", "same-site", false},
	} {
		header := http.Header{}
		if tc.origin != "" {
			header.Set("Origin", tc.origin)
		}
		if tc.site != "" {
			header.Set("Sec-Fetch-Site", tc.site)
		}
		conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws?scope=dashboard", header)
		if conn != nil {
			conn.Close()
		}
		if resp != nil {
			resp.Body.Close()
		}
		if tc.allowed {
			if err != nil {
				t.Errorf("%q site %q: %v", tc.origin, tc.site, err)
			}
		} else if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Errorf("expected refusal for %q site %q, got %v", tc.origin, tc.site, err)
		}
	}
}
