package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/recovery"
	"github.com/launcher-sidecar/internal/store"
)

const runtimeSnapshotMaxAge = 30 * time.Second

// Share a bounded system snapshot across cards. Rendering never blocks on WMI;
// start requests fresh evidence under the existing startup lock.
type runtimeMonitor struct {
	mu         sync.RWMutex
	gate       chan struct{}
	wake       chan struct{}
	generation uint64
	ended      map[string]uint64
	read       func() (recovery.RuntimeSnapshot, error)
	snapshot   recovery.RuntimeSnapshot
	checked    time.Time
	err        error
	diagnoses  map[string]cachedPortDiagnosis
	views      map[string]observedProject
}

type observedProject struct {
	config string
	state  recovery.Observation
}

type cachedPortDiagnosis struct {
	config      string
	expires     time.Time
	observation recovery.Observation
}

// Every consumer (cards, start checks, conflict resolution and restart plans)
// receives the same project boundaries alongside the process snapshot.
func (s *Server) readProjectRuntimeSnapshot() (recovery.RuntimeSnapshot, error) {
	snapshot, err := recovery.ReadRuntimeSnapshot()
	if err != nil {
		return snapshot, err
	}
	projects, err := s.Store.ListApps()
	if err != nil {
		return recovery.RuntimeSnapshot{}, err
	}
	snapshot.Projects = projects
	snapshot.LauncherPID = os.Getpid()
	for _, rt := range s.Manager.Registry.All() {
		if s.Manager.Registry.IsRunning(rt.AppID) {
			snapshot.ManagedRoots = append(snapshot.ManagedRoots, recovery.ProcessOwner{AppID: rt.AppID, PID: rt.RootPID, Created: rt.RootCreated})
			if h := rt.ProcessHandle; h != nil {
				members, _, err := h.Members()
				if err != nil {
					// A job handle can close while a slow survey is reading it.
					if current, ok := s.Manager.Registry.Get(rt.AppID); !ok || current != rt || !s.Manager.Registry.IsRunning(rt.AppID) {
						continue
					}
					return recovery.RuntimeSnapshot{}, err
				}
				for pid, created := range members {
					snapshot.ManagedRoots = append(snapshot.ManagedRoots, recovery.ProcessOwner{AppID: rt.AppID, PID: pid, Created: strconv.FormatUint(created, 10), Inherited: pid != rt.RootPID})
				}
			}
		}
	}
	return snapshot, nil
}

func (m *runtimeMonitor) refresh(ctx context.Context) error {
	_, err := m.fresh(ctx)
	return err
}

// Share only scans that began after this request. In particular a start
// following a stop must never reuse a scan that still included the old PID.
func (m *runtimeMonitor) fresh(ctx context.Context) (recovery.RuntimeSnapshot, error) {
	m.mu.RLock()
	requested := m.generation
	m.mu.RUnlock()
	select {
	case m.gate <- struct{}{}:
	case <-ctx.Done():
		return recovery.RuntimeSnapshot{}, ctx.Err()
	}
	defer func() { <-m.gate }()
	if err := ctx.Err(); err != nil {
		return recovery.RuntimeSnapshot{}, err
	}
	m.mu.Lock()
	if m.generation != requested && time.Since(m.checked) <= runtimeSnapshotMaxAge {
		snapshot, err := m.snapshot, m.err
		m.mu.Unlock()
		return snapshot, err
	}
	m.generation++
	m.mu.Unlock()
	// Processes are read first. A slow query must not reset their age when it
	// eventually completes, including when a subsequent attempt succeeds.
	checked := time.Now()
	snapshot, err := m.read()
	// A timed-out OS query has no evidence to publish. Allow one prompt
	// retry of the *read* before invalidating every idle card. Never repeat
	// launch/stop work or extend permission to use an expired snapshot.
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		log.Print("[runtime-check] process query timed out; retrying snapshot")
		checked = time.Now()
		snapshot, err = m.read()
	}
	views := make(map[string]observedProject, len(snapshot.Projects))
	if err == nil {
		snapshot = recovery.PrepareSnapshot(snapshot)
		for _, a := range snapshot.Projects {
			if a != nil {
				views[a.ID] = observedProject{config: launchFingerprint(a), state: snapshot.Observe(a)}
			}
		}
	}
	if err == nil && time.Since(checked) > runtimeSnapshotMaxAge {
		err = context.DeadlineExceeded
	}
	if err != nil {
		snapshot, views = recovery.RuntimeSnapshot{}, nil
		log.Printf("[runtime-check] snapshot failed: %v", err)
	}
	m.mu.Lock()
	m.snapshot, m.err, m.checked, m.views = snapshot, err, checked, views
	for id, ended := range m.ended {
		if m.generation > ended {
			delete(m.ended, id)
		}
	}
	m.mu.Unlock()
	// The inventory is shared, but permission to act belongs to this request.
	if err := ctx.Err(); err != nil {
		return recovery.RuntimeSnapshot{}, err
	}
	return snapshot, err
}

// Coalesce rapid starts. The delayed scan also sees the spawned interpreter's
// workers. A signal arriving during a scan schedules one more, never a backlog.
func (m *runtimeMonitor) requestScan() {
	if m == nil {
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *runtimeMonitor) endedRun(id string) {
	m.mu.Lock()
	if m.ended == nil {
		m.ended = map[string]uint64{}
	}
	m.ended[id] = m.generation
	delete(m.diagnoses, id)
	m.mu.Unlock()
	m.requestScan()
}

func (s *Server) observeRuntime(a *store.App) *recovery.Observation {
	if s.runtimeMonitor == nil || s.Manager.Registry.IsRunning(a.ID) {
		return nil
	}
	known, err := s.Store.ListLatestServicesByApp(a.ID)
	return s.observeWithHistory(a, known, err)
}

func (s *Server) observeWithHistory(a *store.App, known []*store.AppService, historyErr error) *recovery.Observation {
	if s.runtimeMonitor == nil || s.Manager.Registry.IsRunning(a.ID) {
		return nil
	}
	m := s.runtimeMonitor
	m.mu.RLock()
	snapshot, checked, err := m.snapshot, m.checked, m.err
	cached := m.diagnoses[a.ID]
	view, found := m.views[a.ID]
	_, ended := m.ended[a.ID]
	m.mu.RUnlock()
	if ended {
		// Stop has verified the process group. Ignore all overlapping scans
		// until a new scan sees the system after that verified exit.
		return &recovery.Observation{State: "clear", Services: []*store.AppService{}}
	}
	if checked.IsZero() {
		return &recovery.Observation{State: "checking", Message: "正在检查项目进程和端口…"}
	}
	if err != nil || historyErr != nil || time.Since(checked) > runtimeSnapshotMaxAge {
		return &recovery.Observation{State: "unknown", Message: "暂时无法确认项目状态，已暂停启动，请稍后重新检查。"}
	}
	config := launchFingerprint(a)
	observation := view.state
	if !found || view.config != config || a.TemporaryPort != nil {
		observation = snapshot.Observe(a)
	}
	observation = observation.WithServices(a, known)
	if cached.expires.After(time.Now()) && cached.config == config && observation.State != "running" {
		return &cached.observation
	}
	return &observation
}

// Reuse the shared process snapshot rather than launching WMI per project and
// discovery tick. Missing/stale evidence postpones discovery, never widens it.
func (s *Server) filterServiceProcesses(id string, members map[int]uint64) map[int]uint64 {
	m := s.runtimeMonitor
	m.mu.RLock()
	snapshot, checked, err := m.snapshot, m.checked, m.err
	m.mu.RUnlock()
	if err != nil || time.Since(checked) > runtimeSnapshotMaxAge {
		return nil
	}
	for _, a := range snapshot.Projects {
		if a.ID == id {
			return recovery.FilterServiceProcesses(a, snapshot, members)
		}
	}
	return nil
}

// Classification uses the same cached process evidence as ownership discovery.
func (s *Server) classifyServiceProcesses(members map[int]uint64) (auxiliary, shared map[int]bool) {
	m := s.runtimeMonitor
	m.mu.RLock()
	snapshot, checked, err := m.snapshot, m.checked, m.err
	m.mu.RUnlock()
	if err != nil || time.Since(checked) > runtimeSnapshotMaxAge {
		return nil, nil
	}
	return recovery.ClassifyServiceProcesses(snapshot, members)
}

func (s *Server) validateLaunch(ctx context.Context, a *store.App, scope recovery.LaunchScope) error {
	if s.runtimeMonitor == nil {
		return nil
	}
	same, pending, err := s.managedConflict(scope)
	if err != nil {
		return fmt.Errorf("暂时无法确认项目状态，已暂停启动，请稍后重新检查。")
	}
	if same {
		return fmt.Errorf("项目已在运行，请勿重复启动。")
	}
	if pending {
		return fmt.Errorf("此固定端口已有项目正在启动，请稍后重试。")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	snapshot, err := s.runtimeMonitor.fresh(ctx)
	if err != nil {
		return fmt.Errorf("暂时无法确认项目状态，已暂停启动，请稍后重新检查。")
	}
	observation := snapshot.ObserveBindings(a, scope.Bindings)
	if observation.State == "running" {
		return fmt.Errorf("%s", observation.Message)
	}
	denied, dualStack, err := freshBindingEvidence(scope.Bindings, snapshot)
	if err != nil {
		return err
	}
	reserved := append(observation.ReservedPorts, denied...)
	if len(reserved) > 0 {
		return fmt.Errorf("端口 %v 被 Windows 保留或拒绝绑定，关闭程序无法释放，请调整项目端口配置", reserved)
	}
	conflicts := append(observation.Conflicts, dualStack...)
	if len(conflicts) > 0 {
		result := portResolution{State: "conflict", Message: "项目端口已被其他程序占用，可查看占用程序并处理", ReservedPorts: []int{}}
		for _, c := range conflicts {
			name := c.Name
			for _, p := range snapshot.Processes {
				if p.PID == c.PID {
					name = filepath.Base(p.Executable)
					break
				}
			}
			result.Conflicts = append(result.Conflicts, portConflict{Port: c.Port, PID: c.PID, Name: name})
		}
		s.cachePortDiagnosis(a, result)
		return fmt.Errorf("%s", result.Message)
	}
	s.runtimeMonitor.mu.Lock()
	delete(s.runtimeMonitor.diagnoses, a.ID)
	s.runtimeMonitor.mu.Unlock()
	return nil
}

type dashboardEvidence struct {
	runtime  *recovery.Observation
	recovery *projectUpdateRecovery
}

func (s *Server) monitorRuntime(ctx context.Context) {
	delay := time.Duration(0)
	retry := time.Second
	var previous map[string]dashboardEvidence
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.runtimeMonitor.wake:
			timer.Stop()
			if delay > 150*time.Millisecond {
				delay = 150 * time.Millisecond
				continue
			}
		case <-timer.C:
		}
		err := s.runtimeMonitor.refresh(ctx)
		if ctx.Err() != nil {
			return
		}
		delay = 10 * time.Second
		if err != nil {
			delay, retry = retry, min(retry*2, 30*time.Second)
		} else {
			retry = time.Second
			s.Launcher.RefreshStarting()
		}
		if s.Hub != nil {
			previous = s.publishRuntimeChanges(previous)
		}
	}
}

// The periodic scan only invalidates cards whose visible evidence changed.
// Recheck browser availability in the background even on quiet healthy runs.
func (s *Server) publishRuntimeChanges(previous map[string]dashboardEvidence) map[string]dashboardEvidence {
	apps, known, err := s.Store.Dashboard()
	if err != nil {
		return previous
	}
	// A diagnosis may have been returned by an explicit check between two
	// identical background observations. Its expiry also invalidates that card.
	m := s.runtimeMonitor
	m.mu.Lock()
	expired := map[string]bool{}
	for id, d := range m.diagnoses {
		if !time.Now().Before(d.expires) {
			expired[id] = true
			delete(m.diagnoses, id)
		}
	}
	m.mu.Unlock()
	update := s.readUpdateRecovery()
	next := make(map[string]dashboardEvidence, len(apps))
	for _, a := range apps {
		check := s.observeWithHistory(a, known[a.ID], nil)
		next[a.ID] = dashboardEvidence{runtime: check, recovery: update.forApp(s, a)}
		if expired[a.ID] || !reflect.DeepEqual(previous[a.ID], next[a.ID]) {
			s.Hub.BroadcastStatus(a.ID, "", "", "")
		}
		if s.webEntries != nil && (check == nil || len(check.Services) > 0) {
			s.projectView(a, known[a.ID], nil, nil)
		}
	}
	return next
}

func (s *Server) handleRuntimeCheck(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !s.startupMu.TryLock() {
		writeError(w, 409, "已有启停操作进行中，请稍后重试")
		return
	}
	defer s.startupMu.Unlock()
	a, err := s.Store.GetApp(id)
	if err != nil || a == nil {
		writeError(w, 404, "app not found")
		return
	}
	var fresh *portResolution
	if s.runtimeMonitor != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if result, _, _, err := s.portEvidence(ctx, id); err == nil {
			fresh = &result
		}
	}
	view := appView(a, s)
	if fresh != nil {
		view["runtimeCheck"] = fresh
	}
	writeJSON(w, 200, view)
}

func (s *Server) rejectUnmanagedControl(w http.ResponseWriter, id string) bool {
	if s.runtimeMonitor == nil || s.Manager.Registry.IsRunning(id) {
		return false
	}
	a, _ := s.Store.GetApp(id)
	if a == nil {
		return false
	}
	// An observation never grants a process handle or permission to terminate.
	if check := s.observeRuntime(a); check != nil && check.State != "clear" {
		writeError(w, 409, "当前未接管项目进程，不能直接停止或重启；请先在原启动位置停止服务。")
		return true
	}
	return false
}
