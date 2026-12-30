package diagnostics

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestJunctionRejectedBeforeAndAfterDiagnosticCache(t *testing.T) {
	for _, child := range []string{".launcher", filepath.Join(".launcher", "diagnostics")} {
		for _, phase := range []string{"initial", "cached"} {
			t.Run(filepath.ToSlash(child)+"/"+phase, func(t *testing.T) {
				root, target := t.TempDir(), t.TempDir()
				st, app := openDiagnosticStore(t, root)
				svc := New(st)
				t.Cleanup(func() { _ = svc.Close() })
				event := Event{AppID: app.ID, Message: "test"}
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				link := filepath.Join(root, child)
				if phase == "cached" {
					if !svc.Record(event) || svc.Flush(ctx) != nil {
						t.Fatal("failed to create the first log")
					}
					if err := os.Rename(link, link+".saved"); err != nil {
						t.Fatal(err)
					}
				} else if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target)
				cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("create test junction: %v %s", err, out)
				}
				t.Cleanup(func() { _ = os.Remove(link) })
				if !svc.Record(event) || svc.Flush(ctx) == nil {
					t.Fatal("wrote diagnostics through a junction")
				}
				if items, err := os.ReadDir(target); err != nil || len(items) != 0 {
					t.Fatal("unexpected writes in target", items, err)
				}
			})
		}
	}
}
