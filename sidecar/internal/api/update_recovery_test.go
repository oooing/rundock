//go:build windows

package api

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/store"
)

func TestUpdateRecoveryLocksQueuedProjectsAndReleasesConfirmedResults(t *testing.T) {
	s := restartTestServer(t)
	path := filepath.Join(s.Store.DataDir(), "desktop-update.json")
	write := func(phase string, remaining []updateProject, failures []string) {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"phase": phase, "remaining": remaining, "failures": failures})
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	projects := []updateProject{{ID: "first", Name: "First"}, {ID: "queued", Name: "Queued"}}
	for _, phase := range []string{"installing", "restoring"} {
		write(phase, projects, nil)
		for _, project := range projects {
			view := appView(&store.App{ID: project.ID, Name: project.Name}, s)
			if state := view["updateRecovery"].(*projectUpdateRecovery); !state.Pending {
				t.Fatal(view)
			}
			for _, action := range []string{"start", "stop", "restart", "restart-confirm", "recover-ports", "resolve-ports", "temporary-port-start"} {
				r := httptest.NewRequest("POST", "/api/apps/"+project.ID+"/"+action, strings.NewReader(`{}`))
				r.RemoteAddr = "127.0.0.1:9876"
				w := httptest.NewRecorder()
				s.Router().ServeHTTP(w, r)
				if w.Code != 409 || !strings.Contains(w.Body.String(), "自动恢复") {
					t.Fatalf("%s %s %s: %d %s", phase, project.ID, action, w.Code, w.Body.String())
				}
			}
			for _, method := range []string{"PATCH", "DELETE"} {
				w := httptest.NewRecorder()
				s.handleAppRoot(w, httptest.NewRequest(method, "/api/apps/"+project.ID, strings.NewReader(`{"cmd":"changed"}`)), project.ID)
				if w.Code != 409 {
					t.Fatalf("%s: %d", method, w.Code)
				}
			}
		}
		w := httptest.NewRecorder()
		s.handleStopAll(w, httptest.NewRequest("POST", "/api/apps/stop-all", nil))
		if w.Code != 409 {
			t.Fatal(w.Code)
		}
		if s.updateRecovery("unrelated") != nil {
			t.Fatal("unrelated project was locked")
		}
	}
	write("restoring", projects[1:], nil)
	if s.updateRecovery("first") != nil || !s.updateRecovery("queued").Pending {
		t.Fatal("completion must unlock only that project")
	}
	write("finished", projects[1:], []string{"Queued：启动超时"})
	if state := s.updateRecovery("queued"); state.Pending || state.Message != "启动超时" {
		t.Fatal(state)
	}
	if s.rejectUpdateRecovery(httptest.NewRecorder(), "queued") {
		t.Fatal("failed recovery must permit manual action")
	}
	s.Manager.Registry.Set("queued", &app.Runtime{AppID: "queued", StartedAt: time.Now().Add(time.Second), Status: app.StatusStarting})
	if s.updateRecovery("queued") != nil {
		t.Fatal("a new manual run must not inherit the automatic failure")
	}
	s.Manager.Registry.Remove("queued")
	for _, phase := range []string{"staged", "scheduled"} {
		write(phase, projects, nil)
		if s.updateRecovery("first") != nil {
			t.Fatal("installation scheduling must not lock running projects")
		}
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if !s.rejectUpdateRecovery(httptest.NewRecorder(), "queued") {
		t.Fatal("unreadable result must not silently unlock")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if s.updateRecovery("queued") != nil {
		t.Fatal("archived result must clear the card state")
	}
}
