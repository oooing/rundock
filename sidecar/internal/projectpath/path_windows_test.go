package projectpath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathSpellingsAndLongDirectory(t *testing.T) {
	for _, path := range []string{`C:\测试 目录\repo`, `\\server\share\project`} {
		if restored := dosPath(WindowsPath(path)); restored != path {
			t.Fatalf("%q became %q", path, restored)
		}
	}
	if _, err := Resolve(""); err == nil {
		t.Fatal("empty path became the current directory")
	}
	root := t.TempDir()
	expected, err := Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	suffix := strings.Repeat(`深层项目目录_0123456789\`, 32)
	child := filepath.Join(root, suffix)
	if err = os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	if actual, err := Resolve(child); err != nil || !strings.EqualFold(actual, filepath.Join(expected, suffix)) {
		t.Fatal("long path truncated", actual, err)
	}
	unlock, err := PinDirectory(child)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if err = os.Rename(child, child+".done"); err != nil {
		t.Fatal("directory handle retained", err)
	}
}
