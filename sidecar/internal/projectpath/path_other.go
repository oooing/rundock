//go:build !windows

package projectpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func Resolve(path string) (string, error) { return filepath.EvalSymlinks(path) }

func IsLink(info fs.FileInfo) bool { return info.Mode()&fs.ModeSymlink != 0 }

// Unix unlink does not follow symlinks. Validate/open the directory itself;
// the Windows implementation additionally denies replacement via sharing flags.
func PinDirectory(path string) (func(), error) {
	before, err := os.Lstat(path)
	if err != nil || !before.IsDir() || IsLink(before) {
		return nil, errors.New("invalid scratch directory")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		f.Close()
		return nil, errors.New("scratch directory replaced")
	}
	return func() { f.Close() }, nil
}
