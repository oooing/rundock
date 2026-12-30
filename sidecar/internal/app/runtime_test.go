package app

import (
	"path/filepath"
	"testing"

	"github.com/launcher-sidecar/internal/store"
)

func TestStopOwnsFinalTransitionAndLateProbeCannotOverwriteRestart(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &store.App{ID: "demo", Name: "run", LastStatus: StatusStarting}
	if err := db.CreateApp(a); err != nil {
		t.Fatal(err)
	}
	m := NewManager(db)
	run := func(id string) *Runtime {
		rt := &Runtime{AppID: a.ID, RunID: id, Status: StatusStarting}
		if err := db.CreateRun(&store.AppRun{AppID: a.ID, ID: id, StartedAt: "2026-12-10T01:00:00Z", Status: rt.Status}); err != nil {
			t.Fatal(err)
		}
		m.Registry.Set(a.ID, rt)
		return rt
	}
	first := run("first")
	if !m.Transition(first, StatusStopping, nil) {
		t.Fatal("stop was not accepted")
	}
	for _, status := range []string{StatusFailed, StatusRunning, StatusStarting, StatusDegraded, StatusStopped} {
		if m.Transition(first, status, nil) {
			t.Fatal("transition during stop", status)
		}
	}
	if !m.FinishStop(first, StatusDegraded, nil) || !m.Transition(first, StatusRunning, nil) {
		t.Fatal("cancelled stop did not restore monitoring")
	}
	m.Transition(first, StatusStopping, nil)
	exit := 0
	m.FinishStop(first, StatusStopped, &exit)
	second := run("second")
	m.Transition(second, StatusRunning, nil)
	m.Registry.RemoveCurrent(first)
	if m.Transition(first, StatusFailed, nil) || !m.Registry.IsRunning(a.ID) {
		t.Fatal("late finalizer took control of the new run")
	}
	if err := db.RecordRunStatus(first.AppID, first.RunID, StatusStopped, &exit); err != nil {
		t.Fatal(err)
	}
	for _, rt := range []*Runtime{first, second, first} {
		svc := &store.AppService{ID: rt.RunID, AppID: rt.AppID, AppRunID: rt.RunID, Port: 3000, URL: "http://localhost:3000/" + rt.RunID}
		if saved, err := db.RecordDiscoveredService(svc); err != nil || saved != (rt == second) {
			t.Fatalf("run %s saved=%t err=%v", rt.RunID, saved, err)
		}
	}
	if db.HasService(first.RunID, 3000) || !db.HasService(second.RunID, 3000) {
		t.Fatal("service from a stale scan was recorded")
	}
	a.Name = "renamed"
	if err := db.UpdateApp(a); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetApp(a.ID)
	if err != nil || got.LastStatus != StatusRunning || got.LastURL != "http://localhost:3000/second" || got.Name != "renamed" {
		t.Fatal(got, err)
	}
	last, err := db.GetLatestRun(a.ID)
	if err != nil || last.ID != second.RunID || last.Status != StatusRunning {
		t.Fatal(last, err)
	}
}
