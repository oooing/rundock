//go:build windows

package recovery

import (
	"path/filepath"
	"testing"

	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/store"
)

func TestReadingAScriptDoesNotStartItsProject(t *testing.T) {
	dir, tools := t.TempDir(), t.TempDir()
	for _, tc := range []struct {
		exe, prefix, entry string
		listening, running bool
	}{
		{"notepad.exe", "", "start.cmd", false, false},
		{"Code.exe", "", "start.cmd", true, false},
		{"git.exe", "diff -- ", "start.cmd", false, false},
		{"powershell.exe", "-Command Get-Content ", "start.ps1", false, false},
		{"powershell.exe", "-NoProfile -File ", "start.ps1", false, true},
		{"cmd.exe", "/d /c ", "start.cmd", false, true},
		{"node.exe", "", "main.cjs", false, true},
		{"python.exe", "-u ", "main.py", false, true},
	} {
		a := &store.App{ID: "fixture", Cwd: dir, EntryScript: filepath.Join(dir, tc.entry)}
		p := Process{PID: 90, Created: "1000", Executable: filepath.Join(tools, tc.exe), CommandLine: tc.exe + " " + tc.prefix + "\"" + a.EntryScript + "\""}
		snapshot := RuntimeSnapshot{Processes: []Process{p}, Projects: []*store.App{a}}
		if tc.listening {
			snapshot.Listeners = []probe.PortListener{{PID: p.PID, Port: 3100}}
		}
		if got := InspectRuntime(a, nil, snapshot); (got.State == "running") != tc.running {
			t.Errorf("%s: %+v", p.CommandLine, got)
		}
	}
}
