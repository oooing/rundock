package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/launcher-sidecar/internal/adapter"
	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/store"
)

func TestRuntimeViewUsesCurrentRunAndClearsTerminalData(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	entry := filepath.Join(t.TempDir(), "start.cmd")
	if err := os.WriteFile(entry, []byte("rem rundock:open http://127.0.0.1:4310/library\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &store.App{ID: "app", Name: "Test", EntryScript: entry, LastStatus: "stopped", LastURL: "http://localhost:4311"}
	if err := st.CreateApp(a); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"old", "new"} {
		if err := st.CreateRun(&store.AppRun{ID: id, AppID: a.ID, PID: 123, Status: "running", StartedAt: "2026-09-09T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertService(&store.AppService{ID: id, AppID: a.ID, AppRunID: id, Port: 4311, URL: a.LastURL, Health: "healthy", DetectedAt: "2026-09-09T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}
	}
	// An old run also had another port. It is retained as history only.
	if err := st.UpsertService(&store.AppService{ID: "other", AppID: a.ID, AppRunID: "old", Port: 4312}); err != nil {
		t.Fatal(err)
	}
	s := New(st, logbus.NewHub(), adapter.NewRegistry())
	defer s.webEntries.close()
	defer s.Diagnostics.Close()
	rt := &app.Runtime{AppID: a.ID, RunID: "new", PID: 456, Status: "starting"}
	s.Manager.Registry.Set(a.ID, rt)
	response := s.startResponse(a.ID, outcomePass, "started")
	row := response["app"].(map[string]any)
	if response["configUpdated"] != false || row["pid"] != 456 || row["runId"] != "new" {
		t.Fatal(response)
	}
	if row["lastUrl"] != "" {
		t.Fatal("unverified configured page must not be advertised", row)
	}
	services := row["services"].([]*store.AppService)
	if len(services) != 1 || services[0].AppRunID != "new" {
		t.Fatal(services)
	}
	// Simulate a completed bulk read whose next scan sees another run.
	next := &app.Runtime{AppID: a.ID, RunID: "next", PID: 457, Status: app.StatusStarting}
	s.Manager.Registry.Set(a.ID, next)
	if live := s.projectView(a, row["knownServices"].([]*store.AppService), nil, nil)["services"].([]*store.AppService); len(live) != 0 {
		t.Fatal("previous run leaked", live)
	}
	s.Manager.Registry.Set(a.ID, rt)
	// Neither a late role change nor the broadcast can cross run boundaries.
	if err := st.SetServiceRole("old", store.RoleBackend); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.handleServiceReidentify(w, httptest.NewRequest("POST", "/", nil), a.ID, "old")
	if historical, err := st.GetService("old"); w.Code != 409 || err != nil || historical.RoleSource != store.RoleSourceManual {
		t.Fatal(w.Code, historical, err)
	}
	messages, off := s.Hub.Register()
	defer off()
	s.broadcastServices(a.ID)
	select {
	case b := <-messages:
		var changed logbus.WSMessage
		if err := json.Unmarshal(b, &changed); err != nil || changed.Type != logbus.WSServices || changed.Run != "new" || len(changed.Services) != 1 || changed.Services[0].ID != "new" {
			t.Fatal(string(b), err)
		}
	default:
		t.Fatal("missing service event")
	}
	for _, terminal := range []string{"stopped", "failed"} {
		rt.SetStatus(terminal) // Also covers the transition before registry cleanup.
		row = appView(a, s)
		if row["pid"] != 0 || row["runId"] != "" || len(row["services"].([]*store.AppService)) != 0 {
			t.Fatal(row)
		}
		known := row["knownServices"].([]*store.AppService)
		if len(known) != 2 || known[0].AppRunID != "new" || known[1].AppRunID != "old" {
			t.Fatal("last known service must survive without becoming a live service", known)
		}
	}
	s.Manager.Registry.Remove(a.ID)
	a.LastStatus = app.StatusStarting
	if stale := appView(a, s); len(stale["services"].([]*store.AppService)) != 0 || stale["status"] == app.StatusStarting {
		t.Fatal("historical services leaked")
	}
	historical, err := st.ListServicesByApp(a.ID)
	if err != nil || len(historical) != 3 {
		t.Fatal("history should be retained", err)
	}
}

func TestEditingMetadataNeverConfirmsChangedEntry(t *testing.T) {
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, logbus.NewHub(), adapter.NewRegistry())
	defer s.Shutdown()
	script := filepath.Join(root, "start.cmd")
	if err = os.WriteFile(script, []byte("echo original"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := hashOf(script)
	if err != nil {
		t.Fatal(err)
	}
	a := &store.App{ID: "patch", Name: "Original", EntryScript: script, Cwd: root, Cmd: "old.cmd", ScriptHash: hash, Confirmed: true, ConfirmedHash: hash}
	if err = st.CreateApp(a); err != nil {
		t.Fatal(err)
	}
	patch := func(path string, want int) *store.App {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"name": "Edited", "entryScript": path})
		w := httptest.NewRecorder()
		s.Router().ServeHTTP(w, httptest.NewRequest("PATCH", "/api/apps/patch", bytes.NewReader(body)))
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
		got, err := st.GetApp("patch")
		if err != nil || got == nil {
			t.Fatal(err)
		}
		return got
	}
	// Nothing from this fixture is executed. Verify the exact confirmation gate.
	for _, name := range []string{"start.cmd", "other.cmd"} {
		path := filepath.Join(root, name)
		if err = os.WriteFile(path, []byte("echo changed\nreg add HKLM\\Software\\X\n"), 0600); err != nil {
			t.Fatal(err)
		}
		got := patch(path, 200)
		if got.EntryScript != path || got.Name != "Edited" {
			t.Fatal(got)
		}
		if path == script && got.ScriptHash != hash {
			t.Fatal("metadata edit promoted the new hash")
		}
		if path != script && (got.ScriptHash != "" || got.Confirmed || got.ConfirmedHash != "" || got.Cmd == "old.cmd") {
			t.Fatal("new file inherited previous command or trust")
		}
		w := httptest.NewRecorder()
		if o, e := s.runPreflight(w, a.ID, ""); e != nil || o != outcomeAbort || w.Code != 409 {
			t.Fatal(o, e, w.Code)
		}
	}
	if got := patch(filepath.Join(root, "missing.cmd"), 400); got.EntryScript != filepath.Join(root, "other.cmd") {
		t.Fatal("invalid replacement persisted")
	}
}

func TestDeleteKeepsProjectAndRunWhenStopCannotConfirmOwnership(t *testing.T) {
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, logbus.NewHub(), adapter.NewRegistry())
	defer s.Shutdown()

	project := &store.App{ID: "keep", Name: "Keep", EntryScript: filepath.Join(root, "start.cmd"), Cwd: root}
	if err := st.CreateApp(project); err != nil {
		t.Fatal(err)
	}
	run := &store.AppRun{ID: "owned", AppID: project.ID, Status: app.StatusRunning}
	if err := st.CreateRun(run); err != nil {
		t.Fatal(err)
	}
	// Simulate a runtime whose process group cannot be verified. Do not
	// launch (or try to terminate) a real process in this regression test.
	rt := &app.Runtime{AppID: project.ID, RunID: run.ID, Status: app.StatusRunning}
	s.Manager.Registry.Set(project.ID, rt)
	defer s.Manager.Registry.Remove(project.ID)
	router := s.Router()
	for attempt := 0; attempt < 2; attempt++ {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/apps/keep", nil))
		if w.Code != 409 || !bytes.Contains(w.Body.Bytes(), []byte("已保留项目")) {
			t.Fatalf("unverified stop: HTTP %d %s", w.Code, w.Body)
		}
		got, err := st.GetApp(project.ID)
		if err != nil || got == nil || got.Name != project.Name {
			t.Fatalf("project lost after failed stop: %v %v", got, err)
		}
		last, err := st.GetLatestRun(project.ID)
		if err != nil || last == nil || last.ID != run.ID || !s.Manager.Registry.IsRunning(project.ID) {
			t.Fatalf("run lost after failed stop: %v %v", last, err)
		}
	}
}
