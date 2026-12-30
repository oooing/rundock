package publisher

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestJunctionRepositoryIdentity(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "repo-link")
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create test junction: %v %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	assertSameRepositoryLock(t, target, link)
	sub := filepath.Join(target, "子目录")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	assertSameRepositoryLock(t, sub, filepath.Join(link, "子目录"))
	if _, err := secureProjectPath(filepath.Dir(link), "repo-link/子目录", true); err == nil {
		t.Fatal("nested junction followed past the selected root")
	}
}
