package publisher

import (
	"encoding/json"
	"github.com/launcher-sidecar/internal/store"
	"path/filepath"
	"testing"
)

func TestRunPresentationUsesFrozenTargetIdentity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "run.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err = st.CreateApp(&store.App{ID: "app", Name: "project", Cwd: t.TempDir(), EntryScript: "start.bat", LastStatus: "stopped"}); err != nil {
		t.Fatal(err)
	}
	selection := store.ReleaseTargetSelection{TargetID: "pc", Publish: true}
	plan := executionPlan{SchemaVersion: executionPlanSchemaVersion, Targets: []planTarget{{ID: "pc", Name: "Saved PC", VersionGroup: "desktop", Selection: selection}}}
	raw, _ := json.Marshal(plan)
	if err = st.CreateReleaseRun(&store.ReleaseRun{ID: "run", AppID: "app", Status: "succeeded", Stage: "completed", ExecutionPlan: raw, SelectedTargets: []store.ReleaseTargetSelection{selection}}); err != nil {
		t.Fatal(err)
	}
	if err = st.CreateReleaseTargetRuns("run", []store.ReleaseTargetSelection{selection}); err != nil {
		t.Fatal(err)
	}
	view, err := (&Service{store: st}).GetRun("run", 0)
	if err != nil || len(view.Targets) != 1 || view.Targets[0].Name != "Saved PC" || view.Targets[0].VersionGroup != "desktop" {
		t.Fatalf("%+v %v", view, err)
	}
}

func TestCompletedReleaseReportsUnreadLogPages(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "pages.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err = st.CreateApp(&store.App{ID: "app", Name: "test", Cwd: t.TempDir(), EntryScript: "start.bat", LastStatus: "stopped"}); err != nil {
		t.Fatal(err)
	}
	if err = st.CreateReleaseRun(&store.ReleaseRun{ID: "run", AppID: "app", Status: "failed", Stage: "preparing"}); err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB().Exec("WITH RECURSIVE ids(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM ids WHERE n<500) INSERT INTO release_logs(release_run_id, stream, text) SELECT 'run','event',n FROM ids"); err != nil {
		t.Fatal(err)
	}
	s := New(st)
	page, err := s.GetRun("run", 0)
	if err != nil || page.HasMoreLogs || len(page.Logs) != 500 {
		t.Fatalf("one page: %+v %v", page, err)
	}
	if _, err = st.AddReleaseLog("run", "error", "last"); err != nil {
		t.Fatal(err)
	}
	page, err = s.GetRun("run", 0)
	if err != nil || !page.HasMoreLogs || len(page.Logs) != 500 {
		t.Fatalf("first page: %+v %v", page, err)
	}
	last, err := s.GetRun("run", page.Logs[499].ID)
	if err != nil || last.HasMoreLogs || len(last.Logs) != 1 || last.Logs[0].Text != "last" {
		t.Fatalf("last page %+v %v", last, err)
	}
}
