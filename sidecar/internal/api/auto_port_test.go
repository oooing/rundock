package api

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/launcher-sidecar/internal/adapter"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/recovery"
	"github.com/launcher-sidecar/internal/store"
)

func TestAutomaticPortsStillBlockDuplicateProject(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st, logbus.NewHub(), adapter.NewRegistry())
	defer s.Diagnostics.Close()
	root := t.TempDir()
	a := &store.App{ID: "auto-port", Cwd: root, EntryScript: filepath.Join(root, "package.json"), PortHints: []int{8055, 8056}}
	snapshot := recovery.RuntimeSnapshot{
		Processes:      []recovery.Process{{PID: 100, Created: "1000", Executable: filepath.Join(root, "server.exe")}},
		Listeners:      []probe.PortListener{{PID: 100, Port: 12345}},
		ReservedRanges: []recovery.PortRange{{Start: 8023, End: 8122}},
	}
	s.runtimeMonitor = &runtimeMonitor{gate: make(chan struct{}, 1), read: func() (recovery.RuntimeSnapshot, error) { return snapshot, nil }}
	if err := s.checkBeforeStart(context.Background(), a); err == nil {
		t.Fatal("project on a dynamically assigned port was started twice")
	}
	// Once that project exits, old ports and unrelated default-port owners do
	// not prevent its own startup program from choosing another port.
	snapshot.Processes = nil
	snapshot.Listeners = []probe.PortListener{{PID: 999, Port: 8055}}
	if err := s.checkBeforeStart(context.Background(), a); err != nil {
		t.Fatalf("optional default ports prevented automatic fallback: %v", err)
	}
}
