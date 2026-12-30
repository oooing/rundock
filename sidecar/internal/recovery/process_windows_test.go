//go:build windows

package recovery

import (
	"os"
	"strings"
	"testing"
)

func TestSnapshotVerifiesTheCurrentProcess(t *testing.T) {
	list, err := Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if p.PID != os.Getpid() {
			continue
		}
		if p.ParentPID != os.Getppid() || p.Created == "" || !SameProcess(p) || !strings.Contains(strings.ToLower(p.CommandLine), "recovery.test") {
			t.Fatal("incomplete process evidence")
		}
		wrong := p
		wrong.Created = "0"
		if SameProcess(wrong) {
			t.Fatal("accepted a missing birth time")
		}
		wrong = p
		wrong.Executable += ".old"
		if SameProcess(wrong) {
			t.Fatal("accepted a substituted process image")
		}
		return
	}
	t.Fatal("missing test process")
}
