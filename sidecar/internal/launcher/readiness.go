package launcher

import (
	"fmt"
	"sort"

	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/entry"
	"github.com/launcher-sidecar/internal/importer"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/store"
)

// Optional entry-script comments: rundock:open/ready <local URL>.
// Legacy rundock:timeout is accepted but no longer limits startup readiness.
// Guessed port hints are never requirements.
type startupReadiness struct {
	openURL   string
	urls      map[int]string
	reached   bool
	listeners *runListeners // current discovery round, confined to watchServices
}

func readStartupReadiness(path string) (*startupReadiness, error) {
	text, err := entry.ReadScript(path)
	if err != nil {
		return nil, err
	}
	d, err := importer.ParseDirectives(text)
	if err != nil {
		return nil, err
	}
	return &startupReadiness{urls: d.Ready, openURL: d.OpenURL}, nil
}

// Only services discovered for this run can satisfy requirements. A stranger
// already listening on the requested port must not make this project ready.
func (r *startupReadiness) pending(svcs []*store.AppService) []string {
	known := map[int]bool{}
	for _, svc := range svcs {
		if svc.Health == "healthy" {
			known[svc.Port] = true
		}
	}
	out := []string{}
	ports := make([]int, 0, len(r.urls))
	for port := range r.urls {
		ports = append(ports, port)
	}
	sort.Ints(ports)
	for _, port := range ports {
		if !known[port] {
			out = append(out, r.urls[port])
		}
	}
	return out
}

// Return true while explicit startup requirements block normal aggregation.
func (l *Launcher) waitForReadiness(rt *app.Runtime, r *startupReadiness, svcs []*store.AppService, checks map[string]*serviceHealthCheck, col *logbus.Collector) bool {
	if r == nil || len(r.urls) == 0 {
		return false
	}
	pending := r.pending(svcs)
	if len(pending) == 0 {
		r.reached = true
		return false
	}
	// Once ready, normal health aggregation (including retry debouncing) applies.
	if r.reached {
		return false
	}
	// A slow build has no listener yet. Only consecutive failed probes of a
	// discovered requirement warrant a warning. Keep polling in either state.
	for _, svc := range svcs {
		check := checks[svc.ID]
		if r.urls[svc.Port] == "" || svc.Health != "unhealthy" || check == nil || check.failures < startupFailureThreshold {
			continue
		}
		if rt.GetStatus() != app.StatusDegraded {
			if col != nil {
				col.Warn(fmt.Sprintf("[就绪] 端口 %d 连续 %d 次检查失败，正在自动重试", svc.Port, startupFailureThreshold))
			}
			l.Manager.Transition(rt, app.StatusDegraded, nil)
		}
		return true
	}
	l.Manager.Transition(rt, app.StatusStarting, nil)
	return true
}
