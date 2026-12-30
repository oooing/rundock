package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/launcher-sidecar/internal/adapter"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/store"
)

func TestStartContinuesWhenPreviousOperationReleasesLock(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, logbus.NewHub(), adapter.NewRegistry())
	defer s.Shutdown()

	request := httptest.NewRequest(http.MethodPost, "/api/apps/missing/start", nil)
	response := httptest.NewRecorder()
	router := s.Router()
	done := make(chan struct{})

	s.startupMu.Lock()
	go func() {
		router.ServeHTTP(response, request)
		close(done)
	}()
	select {
	case <-done:
		s.startupMu.Unlock()
		t.Fatalf("start returned while another operation held the lock: %d %s", response.Code, response.Body)
	case <-time.After(250 * time.Millisecond):
		s.startupMu.Unlock()
	}

	select {
	case <-done:
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "app not found: missing") {
			t.Fatalf("start did not reach preflight: %d %s", response.Code, response.Body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("start did not continue after the lock was released")
	}
}

func TestWaitForStartTurnCancelsWhileBusy(t *testing.T) {
	s := &Server{}
	s.startupMu.Lock()
	defer s.startupMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if s.waitForStartTurn(ctx) || ctx.Err() != context.DeadlineExceeded {
		t.Fatal("start wait did not honor the request deadline")
	}
}

func TestIndependentOperationsShareOnlyTheShutdownBarrier(t *testing.T) {
	server := restartTestServer(t)
	begin := func(id string) bool {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/apps/"+id+"/stop", nil)
		return server.beginOperation(w, r, id, false)
	}
	if !begin("first") || !begin("second") {
		t.Fatal("unrelated projects serialized")
	}
	defer server.endOperation("second")
	if begin("first") {
		t.Fatal("duplicate allowed")
	}
	if server.startupMu.TryLock() {
		t.Fatal("exclusive update raced a running operation")
	}
	root := t.TempDir()
	if !server.operations.claim(&store.App{ID: "first", Cwd: root, HealthURL: "http://127.0.0.1:3011/"}) {
		t.Fatal("first reservation")
	}
	if server.operations.claim(&store.App{ID: "second", Cwd: root}) {
		t.Fatal("duplicate directory")
	}
	other := &store.App{ID: "second", Cwd: t.TempDir(), HealthURL: "http://127.0.0.1:3011/"}
	if server.operations.claim(other) {
		t.Fatal("same binding")
	}
	server.endOperation("first")
	if !server.operations.claim(other) {
		t.Fatal("released binding remains occupied")
	}
}
