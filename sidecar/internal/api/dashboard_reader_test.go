package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/store"
)

func TestDashboardReadsCommittedStateWhileWriting(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "项目 数据.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.CreateApp(&store.App{ID: "a", Name: "before"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertService(&store.AppService{ID: "s", AppID: "a", AppRunID: "r", Port: 8010}); err != nil {
		t.Fatal(err)
	}
	server := &Server{Store: st, Manager: app.NewManager(st), webEntries: newWebEntryCache()}
	list := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		server.handleApps(w, httptest.NewRequest(http.MethodGet, "/api/apps", nil))
		return w
	}
	check := func(w *httptest.ResponseRecorder, name string, port int) {
		t.Helper()
		var rows []struct {
			Name          string
			KnownServices []store.AppService
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rows) != nil ||
			len(rows) != 1 || rows[0].Name != name || len(rows[0].KnownServices) != 1 || rows[0].KnownServices[0].Port != port {
			t.Fatalf("expected %s, port %d, got %d %s", name, port, w.Code, w.Body.String())
		}
	}
	tx, err := st.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE apps SET name='after' WHERE id='a'"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE app_services SET port=8020 WHERE id='s'"); err != nil {
		t.Fatal(err)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- list() }()
	select {
	case w := <-result:
		check(w, "before", 8010)
	case <-time.After(2 * time.Second):
		tx.Rollback()
		<-result
		t.Fatal("GET /api/apps waited for the writer")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	check(list(), "after", 8020)
}
