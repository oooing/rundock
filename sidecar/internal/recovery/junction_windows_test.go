package recovery

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/store"
)

func TestJunctionCannotBypassProjectScope(t *testing.T) {
	for _, invalid := range []string{"", ".", "relative"} {
		if got := ScopeOf(&store.App{Cwd: invalid}).Root; got != "" {
			t.Fatalf("invalid root %q became %q", invalid, got)
		}
	}
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "别名")
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create test junction: %v %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	project := &store.App{ID: "alias", Cwd: link, EntryScript: filepath.Join(link, "scripts", "start.cmd")}
	if !ScopeOf(project).SameRoot(ScopeOf(&store.App{ID: "other", Cwd: target})) {
		t.Error("project can start twice through a junction")
	}
	worker := filepath.Join(t.TempDir(), "node.exe")
	nested := &store.App{ID: "nested", Cwd: filepath.Join(target, "nested")}
	if err := os.Mkdir(nested.Cwd, 0700); err != nil {
		t.Fatal(err)
	}
	both := PrepareSnapshot(RuntimeSnapshot{
		Projects:  []*store.App{project, nested},
		Processes: []Process{{PID: 101, Created: "50", Executable: worker, CommandLine: "node \"" + filepath.Join(link, "nested", "server.js") + "\""}},
		Listeners: []probe.PortListener{{Port: 4578, PID: 101}},
	})
	if len(both.Observe(project).Services) > 0 || len(both.Observe(nested).Services) != 1 {
		t.Error("child project attributed to its parent via junction")
	}
	for _, root := range []string{link, target} {
		s := RuntimeSnapshot{
			Projects:  []*store.App{project},
			Processes: []Process{{PID: 100, Created: "50", Executable: worker, CommandLine: "node \"" + filepath.Join(root, "app.js") + "\""}},
			Listeners: []probe.PortListener{{Port: 4567, PID: 100}},
		}
		if view := PrepareSnapshot(s).Observe(project); view.PID != 100 || len(view.Services) != 1 {
			t.Error("missed worker", root, view)
		}
		s.Listeners = nil
		s.Processes[0].Executable = filepath.Join(t.TempDir(), "cmd.exe")
		s.Processes[0].CommandLine = "cmd.exe /c \"" + filepath.Join(root, "scripts", "start.cmd") + "\""
		if view := PrepareSnapshot(s).Observe(project); view.PID != 100 {
			t.Error("missed starting script", root, view)
		}
	}
}
