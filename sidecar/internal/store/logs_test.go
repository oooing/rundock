package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestLogWindowAcrossArchivesAndRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	entries := make([]LogEntry, 800)
	for i := range entries {
		entries[i] = LogEntry{Stream: "stdout", Level: "info", Text: fmt.Sprintf("row-%03d", i)}
	}
	entries[0].Text = "100%_done 旧日志"
	for i := 0; i < len(entries); i += 100 {
		if err := s.InsertLogs("a", entries[i:i+50]); err != nil {
			t.Fatal(err)
		}
		if _, err := s.InsertLog("b", "event", "error", "keep"); err != nil {
			t.Fatal(err)
		}
		if err := s.InsertLogs("a", entries[i+50:i+100]); err != nil {
			t.Fatal(err)
		}
	}
	for {
		n, err := s.ArchiveLogs("a", 120)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	var n int
	if err := s.DB().QueryRow("SELECT COUNT(*) FROM logs WHERE app_run_id='a'").Scan(&n); err != nil || n != 120 {
		t.Fatalf("hot logs: %d %v", n, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, item := range []struct {
		since, before int64
		size, first   int
	}{
		{0, 0, 500, 300}, {0, entries[650].ID, 500, 150}, {entries[178].ID, 0, 500, 179},
		{entries[680].ID, 0, 119, 681}, {0, entries[5].ID, 5, 0}, {0, 0, 800, 0},
	} {
		page, err := s.LogPage("a", "", item.since, item.before, max(500, item.size))
		if err != nil || len(page) != item.size {
			t.Fatalf("page %+v: %d %v", item, len(page), err)
		}
		for i, e := range page {
			if e.ID != entries[item.first+i].ID || e.Text != entries[item.first+i].Text || e.AppRunID != "a" {
				t.Fatalf("order or content: %+v at %d", e, i)
			}
		}
	}
	matches, err := s.SearchLogs("a", "%_DONE", 50)
	if err != nil || len(matches) != 1 || matches[0].Text != entries[0].Text {
		t.Fatalf("literal search: %v %v", matches, err)
	}
	other, err := s.RecentLogs("b", 0, 100)
	if err != nil || len(other) != 8 {
		t.Fatalf("other run: %d, %v", len(other), err)
	}
}

func TestLogSearchMatchesBeforeAndAfterArchiving(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, message := range []string{"提示 ÉCHEC 失败", "other", "提示 ÉCHEC 失败", "done"} {
		if _, err := s.InsertLog("a", "stdout", "error", message); err != nil {
			t.Fatal(err)
		}
	}
	check := func() {
		t.Helper()
		page, err := s.LogPage("a", "échec 失败", 0, 0, 2)
		if err != nil || len(page) != 2 || page[0].ID >= page[1].ID {
			t.Fatalf("got %d matches instead of 2: %v", len(page), err)
		}
		next, err := s.LogPage("a", "échec 失败", page[0].ID, 0, 1)
		if err != nil || len(next) != 1 || next[0].ID != page[1].ID {
			t.Fatal("wrong forward cursor", next, err)
		}
	}
	check()
	if n, err := s.ArchiveLogs("a", 2); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	check()
}

func TestLogWritesAndArchivesRollbackAsAUnit(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.DB().Exec("CREATE TRIGGER fail_write BEFORE INSERT ON logs WHEN NEW.text='blocked' BEGIN SELECT RAISE(ABORT,'write blocked'); END"); err != nil {
		t.Fatal(err)
	}
	entries := []LogEntry{{Text: "first"}, {Text: "blocked"}}
	if err = s.InsertLogs("a", entries); err == nil {
		t.Fatal("failed transaction reported success")
	}
	rows, err := s.RecentLogs("a", 0, 3)
	if err != nil || len(rows) != 0 {
		t.Fatalf("partial commit: %v %v", rows, err)
	}
	entries[1].Text = "last"
	if err = s.InsertLogs("a", entries); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB().Exec("CREATE TRIGGER fail_delete BEFORE DELETE ON logs BEGIN SELECT RAISE(ABORT,'busy'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ArchiveLogs("a", 1); err == nil {
		t.Fatal("archive should not commit")
	}
	rows, err = s.RecentLogs("a", 0, 3)
	if err != nil || len(rows) != 2 || rows[0].Text != "first" || rows[1].Text != "last" {
		t.Fatalf("archive changed records: %v %v", rows, err)
	}
	var count int
	if err = s.DB().QueryRow("SELECT COUNT(*) FROM log_archive").Scan(&count); err != nil || count != 0 {
		t.Fatal("orphaned archive")
	}
}

func TestLatestRunSurvivesClockRollback(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "runs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, stamp := range []string{"2026-12-29T01:00:00Z", "2026-12-29T01:00:00.0001Z", "2026-12-28T00:00:00Z"} {
		run := &AppRun{ID: fmt.Sprintf("r%d", i), AppID: "p", Status: "starting", StartedAt: stamp}
		if err := s.CreateRun(run); err != nil {
			t.Fatal(err)
		}
		if latest, err := s.GetLatestRun(run.AppID); err != nil || latest == nil || latest.ID != run.ID {
			t.Fatal("wrong latest run", latest, err)
		}
	}
}

func TestMissingRunCannotAcceptLifecycleWrites(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, err := range []error{
		s.UpdateRunPID("missing", 2, 2),
		s.UpdateServiceProbe("missing", "healthy", "", "", ""),
		s.UpdateServiceStatusScope("missing", "required"),
		s.RecordRunStatus("other-app", "missing", "failed", nil),
		s.UpdateApp(&App{ID: "absent"}),
	} {
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("missing row reported as saved: %v", err)
		}
	}
}
