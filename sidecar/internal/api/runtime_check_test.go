package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/launcher-sidecar/internal/adapter"
	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/recovery"
	"github.com/launcher-sidecar/internal/store"
)

func TestRuntimeChecksRecoverWithoutMutatingHistoryOrGrantingControl(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, logbus.NewHub(), adapter.NewRegistry())
	defer s.Diagnostics.Close()
	root := t.TempDir()
	// The departed-process check really tests whether this port is free. Do
	// not collide with a user's running WXT/Vite server on the default 3000.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	a := &store.App{ID: "app", Name: "Fixture", Cwd: root, EntryScript: filepath.Join(root, "start.cmd"), LastStatus: "stopped", HealthURL: fmt.Sprintf("http://localhost:%d", port), LastURL: "http://localhost:1", PortHints: []int{port}}
	if err := st.CreateApp(a); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateRun(&store.AppRun{ID: "history", AppID: a.ID, Status: "stopped", StartedAt: "2026-09-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	snapshot := recovery.RuntimeSnapshot{Processes: []recovery.Process{{PID: 100, Created: "1000", Executable: filepath.Join(root, "server.exe")}}, Listeners: []probe.PortListener{{PID: 100, Port: port}}}
	var readErr error
	s.runtimeMonitor = &runtimeMonitor{gate: make(chan struct{}, 1), read: func() (recovery.RuntimeSnapshot, error) { return snapshot, readErr }}
	s.Launcher.BeforeStart = s.validateLaunch
	if got := appView(a, s)["status"]; got != "checking" {
		t.Fatal("unverified state flashed stopped", got)
	}
	if err := s.checkBeforeStart(context.Background(), a); err == nil {
		t.Fatal("duplicate start allowed")
	}
	row := appView(a, s)
	if row["status"] != "running" || row["runId"] != "" || row["pid"] != 100 {
		t.Fatal(row)
	}
	if row["lastUrl"] != "" {
		t.Fatal("unverified address shown as current page", row["lastUrl"])
	}
	if len(s.Manager.Registry.All()) != 0 {
		t.Fatal("observer gained managed process ownership")
	}
	for _, operation := range []string{"stop", "restart"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/apps/app/"+operation, nil)
		s.Router().ServeHTTP(w, r)
		if w.Code != 409 {
			t.Fatal(operation, w.Code, w.Body.String())
		}
	}
	history, _ := st.GetLatestRun(a.ID)
	if history.ID != "history" || history.Status != "stopped" {
		t.Fatal("history was rewritten", history)
	}
	// Temporary network/permission failure must neither report stopped nor allow start.
	readErr = errors.New("process query failed")
	if err := s.checkBeforeStart(context.Background(), a); err == nil {
		t.Fatal("unverified start allowed")
	}
	if got := appView(a, s)["status"]; got != "unknown" {
		t.Fatal(got)
	}
	// A successful recheck clears a departed process without relaunching it.
	readErr, snapshot = nil, recovery.RuntimeSnapshot{}
	if err := s.checkBeforeStart(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if got := appView(a, s)["status"]; got != "stopped" {
		t.Fatal(got)
	}
	// A new owner appears after the card's clear snapshot; fresh start check blocks it.
	snapshot.Listeners = []probe.PortListener{{PID: 999, Port: port}}
	if err := s.checkBeforeStart(context.Background(), a); err == nil {
		t.Fatal("stale clear snapshot allowed conflicting start")
	}
	if got := s.observeRuntime(a); got.State != "conflict" {
		t.Fatal(got)
	}
	// Existing managed state wins over process-scan errors and keeps the true run.
	s.Manager.Registry.Set(a.ID, &app.Runtime{AppID: a.ID, RunID: "managed", PID: 456, Status: "running"})
	readErr = errors.New("offline")
	_ = s.runtimeMonitor.refresh(context.Background())
	row = appView(a, s)
	if row["status"] != "running" || row["runId"] != "managed" || row["runtimeCheck"] != nil {
		t.Fatal(row)
	}
	duplicate := *a
	duplicate.ID = "duplicate-card"
	if err := s.checkBeforeStart(context.Background(), &duplicate); err == nil {
		t.Fatal("duplicate project card allowed a second process")
	}
}

func TestRuntimeCheckBusyTimeoutAndStartupSerialization(t *testing.T) {
	m := &runtimeMonitor{gate: make(chan struct{}, 1), read: func() (recovery.RuntimeSnapshot, error) {
		t.Fatal("busy scan must not start another query")
		return recovery.RuntimeSnapshot{}, nil
	}}
	m.gate <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := m.refresh(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	s := &Server{}
	s.startupMu.Lock()
	defer s.startupMu.Unlock()
	for _, operation := range []string{"start", "restart"} {
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, httptest.NewRequest("POST", "/api/apps/app/"+operation, nil))
		if w.Code != 409 {
			t.Fatal(operation, w.Code)
		}
	}
}

func TestRuntimeNotificationsOnlyForChangesAndExpiredDiagnoses(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	a := &store.App{ID: "test", Name: "test", Cwd: dir, EntryScript: filepath.Join(dir, "start.cmd"), LastStatus: "stopped"}
	if err := st.CreateApp(a); err != nil {
		t.Fatal(err)
	}
	a, err = st.GetApp(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := recovery.RuntimeSnapshot{Projects: []*store.App{a}}
	m := &runtimeMonitor{gate: make(chan struct{}, 1), read: func() (recovery.RuntimeSnapshot, error) { return snapshot, nil }}
	s := &Server{Store: st, Manager: app.NewManager(st), Hub: logbus.NewHub(), runtimeMonitor: m}
	events, closeSub := s.Hub.Register()
	defer closeSub()
	var previous map[string]dashboardEvidence
	scan := func(want string, notify bool) {
		t.Helper()
		if err := m.refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		previous = s.publishRuntimeChanges(previous)
		if previous[a.ID].runtime.State != want {
			t.Fatal(previous[a.ID])
		}
		select {
		case <-events:
			if !notify {
				t.Fatal("unchanged card refreshed", want)
			}
		default:
			if notify {
				t.Fatal("missed transition", want)
			}
		}
	}
	scan("clear", true)
	scan("clear", false)
	journal := filepath.Join(st.DataDir(), "desktop-update.json")
	if err := os.WriteFile(journal, []byte(`{"phase":"finished","remaining":[{"id":"test","name":"test"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	scan("clear", true)
	scan("clear", false)
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	scan("clear", true)
	scan("clear", false)
	snapshot.Processes = []recovery.Process{{PID: 20, Created: "10", Executable: filepath.Join(dir, "server.exe")}}
	snapshot.Listeners = []probe.PortListener{{PID: 20, Port: 9101}}
	scan("running", true)
	scan("running", false)
	snapshot.Listeners[0].Port = 9102
	scan("running", true)
	snapshot.Listeners = nil
	scan("clear", true)
	// A manual diagnosis can expire entirely between periodic scans.
	s.cachePortDiagnosis(a, portResolution{State: "conflict"})
	entry := m.diagnoses[a.ID]
	entry.expires = time.Now().Add(-time.Second)
	m.diagnoses[a.ID] = entry
	scan("clear", true)
	scan("clear", false)
}

func TestSnapshotTakenDuringStopCannotReviveTheOldRun(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	m := &runtimeMonitor{gate: make(chan struct{}, 1)}
	reads := 0
	m.read = func() (recovery.RuntimeSnapshot, error) {
		reads++
		if reads == 1 {
			close(entered)
			<-release
		}
		return recovery.RuntimeSnapshot{}, nil
	}
	done := make(chan error, 1)
	go func() { done <- m.refresh(context.Background()) }()
	<-entered
	m.endedRun("app")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, pending := m.ended["app"]; !pending {
		t.Fatal("stale scan accepted after stop")
	}
	if err := m.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, pending := m.ended["app"]; pending || reads != 2 {
		t.Fatal("fresh start skipped recheck")
	}
}

func (s *Server) checkBeforeStart(ctx context.Context, a *store.App) error {
	return s.validateLaunch(ctx, a, recovery.ScopeOf(a))
}

func TestPendingLaunchReservesRequiredButNotSuggestedPorts(t *testing.T) {
	s := restartTestServer(t)
	first := &store.App{ID: "one", Name: "first", Cwd: t.TempDir(), HealthURL: "http://127.0.0.1:18055/", PortHints: []int{18056}}
	if err := s.Store.CreateApp(first); err != nil {
		t.Fatal(err)
	}
	rt := &app.Runtime{AppID: first.ID, Status: app.StatusStarting}
	s.Manager.Registry.Set(first.ID, rt)
	next := &store.App{ID: "next", Cwd: t.TempDir(), HealthURL: first.HealthURL}
	for _, tc := range []struct {
		url     string
		blocked bool
	}{
		{first.HealthURL, true}, {"http://[::1]:18055", false}, {"http://127.0.0.1:18056", false}, {"", false},
	} {
		next.HealthURL = tc.url
		duplicate, pending, err := s.managedConflict(recovery.ScopeOf(next))
		if err != nil || duplicate || pending != tc.blocked {
			t.Fatalf("binding %s blocked=%t %v", tc.url, pending, err)
		}
	}
	s.Manager.Registry.Remove(first.ID)
	next.HealthURL = first.HealthURL
	if _, blocked, err := s.managedConflict(recovery.ScopeOf(next)); err != nil || blocked {
		t.Fatal("failed to release startup binding", err)
	}
}

func TestTransientSnapshotTimeoutDoesNotClearOrAuthorize(t *testing.T) {
	calls := 0
	m := &runtimeMonitor{gate: make(chan struct{}, 1)}
	m.read = func() (recovery.RuntimeSnapshot, error) {
		calls++
		if calls == 2 {
			return recovery.RuntimeSnapshot{LauncherPID: 44}, nil
		}
		return recovery.RuntimeSnapshot{}, fmt.Errorf("process query: %w", context.DeadlineExceeded)
	}
	got, err := m.fresh(context.Background())
	if err != nil || got.LauncherPID != 44 || m.err != nil || m.snapshot.LauncherPID != 44 || calls != 2 {
		t.Fatal(err, calls, got.LauncherPID)
	}
	got, err = m.fresh(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || calls != 4 || m.err == nil || m.snapshot.LauncherPID != 0 || got.LauncherPID != 0 {
		t.Fatal("used stale evidence", err, calls, got.LauncherPID)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.read = func() (recovery.RuntimeSnapshot, error) {
		calls++
		cancel()
		return recovery.RuntimeSnapshot{}, context.DeadlineExceeded
	}
	if _, err = m.fresh(ctx); !errors.Is(err, context.Canceled) || calls != 5 {
		t.Fatal(err, calls)
	}
}

func TestCanceledCallerDoesNotInvalidateSharedSnapshot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := &runtimeMonitor{gate: make(chan struct{}, 1)}
	m.read = func() (recovery.RuntimeSnapshot, error) {
		cancel()
		return recovery.RuntimeSnapshot{LauncherPID: 55}, nil
	}
	got, err := m.fresh(ctx)
	if !errors.Is(err, context.Canceled) || got.LauncherPID != 0 {
		t.Fatal("canceled request received actionable evidence", got.LauncherPID, err)
	}
	if m.err != nil || m.snapshot.LauncherPID != 55 || m.checked.IsZero() {
		t.Fatal("canceled request discarded a completed scan", m.err, m.snapshot.LauncherPID)
	}
}

func TestSnapshotAgeStartsWhenEvidenceIsRead(t *testing.T) {
	var first, second time.Time
	m := &runtimeMonitor{gate: make(chan struct{}, 1)}
	m.read = func() (recovery.RuntimeSnapshot, error) {
		if first.IsZero() {
			first = time.Now()
			time.Sleep(10 * time.Millisecond)
			return recovery.RuntimeSnapshot{}, context.DeadlineExceeded
		}
		second = time.Now()
		time.Sleep(10 * time.Millisecond)
		return recovery.RuntimeSnapshot{LauncherPID: 12}, nil
	}
	if err := m.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.checked.Before(first) || m.checked.After(second) {
		t.Fatal("snapshot age must include time spent reading the successful attempt", first, m.checked, second)
	}
}
