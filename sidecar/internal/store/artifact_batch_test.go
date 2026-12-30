package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTargetArtifactCaptureIsAtomicAndTargetSpecific(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "artifacts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	createReleaseTestApp(t, s, "app")
	if err := s.CreateReleaseRun(&ReleaseRun{ID: "build", AppID: "app", Status: "running", Stage: "target_build"}); err != nil {
		t.Fatal(err)
	}
	replace := func(target string, paths ...string) error {
		files := make([]ReleaseArtifact, len(paths))
		for i, p := range paths {
			files[i].Path = p
		}
		return s.ReplaceTargetArtifacts(context.Background(), "build", target, files)
	}
	for _, target := range []string{"a", "b"} {
		if err := replace(target, "before"); err != nil {
			t.Fatal(err)
		}
	}
	// SQLite rejects duplicate paths after the first statement has succeeded.
	if err := replace("a", "half", "half"); err == nil {
		t.Fatal("missing constraint error")
	}
	rows, err := s.ReleaseArtifacts("build")
	if err != nil || len(rows) != 2 || rows[0].Path != "before" || rows[1].Path != "before" {
		t.Fatalf("lost checkpoint after failure: %v %v", rows, err)
	}
	if err := replace("a", "after"); err != nil {
		t.Fatal(err)
	}
	rows, err = s.ReleaseArtifacts("build")
	if err != nil || len(rows) != 2 || rows[0].Path != "after" || rows[1].Path != "before" {
		t.Fatalf("incorrect replacement: %v %v", rows, err)
	}
}

func TestLocalBuildTerminalSnapshotRollsBackOnWriteError(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "atomic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	createReleaseTestApp(t, s, "app")
	run := &ReleaseRun{ID: "local", AppID: "app", Status: "running", Stage: "local_build", SelectedTargets: []ReleaseTargetSelection{{TargetID: "a"}, {TargetID: "b"}}}
	if err = s.CreateReleaseRun(run); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateReleaseTargetRun(run.ID, "a", "succeeded", "completed", "", "", true, true); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateReleaseTargetRun(run.ID, "b", "running", "build", "", "", true, false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("CREATE TRIGGER fail_last_log BEFORE INSERT ON release_logs BEGIN SELECT RAISE(ABORT, 'full'); END"); err != nil {
		t.Fatal(err)
	}
	check := func(status string, n int) {
		t.Helper()
		got, err := s.GetReleaseRun(run.ID)
		if err != nil || got == nil || got.Status != status {
			t.Fatal("parent", got, err)
		}
		targets, err := s.ReleaseTargetRuns(run.ID)
		if err != nil || len(targets) != 2 || targets[0].Status != "succeeded" || targets[1].Status != status {
			t.Fatal("targets", targets, err)
		}
		logs, err := s.ReleaseLogs(run.ID, 0, 10)
		if err != nil || len(logs) != n {
			t.Fatal("log", logs, err)
		}
	}
	if s.StopLocalBuild(run, "local_build", "local_build_cancelled", "cancelled") == nil {
		t.Fatal("injected failure ignored")
	}
	check("running", 0)
	if _, err = s.db.Exec("DROP TRIGGER fail_last_log"); err != nil {
		t.Fatal(err)
	}
	if err = s.StopLocalBuild(run, "local_build", "local_build_cancelled", "cancelled"); err != nil {
		t.Fatal(err)
	}
	check("cancelled", 1)
	if s.StopLocalBuild(run, "local_build", "local_build_interrupted", "late") == nil {
		t.Fatal("late interruption overwrote cancellation")
	}
	check("cancelled", 1)
}
