package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/recovery"
	"github.com/launcher-sidecar/internal/store"
)

// Ordinary actions share startupMu. Shutdown, update, takeover and port
// resolution keep their original exclusive lock across all affected projects.
type projectOperations struct {
	mu     sync.Mutex
	active map[string]recovery.LaunchScope
}

// Before the first listener is visible we already know which ports are
// mandatory. Remember them through startup without reserving optional hints.
func (s *Server) managedConflict(scope recovery.LaunchScope) (sameRoot, pendingPort bool, err error) {
	for _, rt := range s.Manager.Registry.All() {
		if !s.Manager.Registry.IsRunning(rt.AppID) {
			continue
		}
		peer, err := s.Launcher.ActiveScope(rt)
		if err != nil {
			return false, false, err
		}
		if scope.SameRoot(peer) {
			return true, false, nil
		}
		if rt.GetStatus() == app.StatusStarting && scope.Overlaps(peer) {
			pendingPort = true
		}
	}
	return false, pendingPort, nil
}

func (o *projectOperations) begin(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.active == nil {
		o.active = map[string]recovery.LaunchScope{}
	}
	if _, ok := o.active[id]; ok {
		return false
	}
	o.active[id] = recovery.LaunchScope{}
	return true
}

// Preflight may have changed the directory or ports; only reserve the final
// configuration. Keep the reservation until the newly spawned run is visible.
func (o *projectOperations) claim(a *store.App) bool {
	claim := recovery.ScopeOf(a)
	o.mu.Lock()
	defer o.mu.Unlock()
	for id, other := range o.active {
		if id != a.ID && claim.Overlaps(other) {
			return false
		}
	}
	o.active[a.ID] = claim
	return true
}

func (s *Server) waitForStartTurn(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if s.startupMu.TryRLock() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
	return false
}

func (s *Server) beginOperation(w http.ResponseWriter, r *http.Request, id string, wait bool) bool {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	var locked bool
	if wait {
		locked = s.waitForStartTurn(r.Context())
	} else {
		locked = s.startupMu.TryRLock()
	}
	if !locked || !s.operations.begin(id) {
		if locked {
			s.startupMu.RUnlock()
		}
		if r.Context().Err() == nil {
			writeError(w, 409, "已有启停操作进行中，请稍后重试")
		}
		return false
	}
	if s.closing.Load() {
		s.endOperation(id)
		writeError(w, http.StatusServiceUnavailable, "后台正在退出")
		return false
	}
	if r.Context().Err() != nil || s.rejectUpdateRecovery(w, id) {
		s.endOperation(id)
		return false
	}
	return true
}

func (s *Server) endOperation(id string) {
	s.operations.mu.Lock()
	delete(s.operations.active, id)
	s.operations.mu.Unlock()
	s.startupMu.RUnlock()
}
