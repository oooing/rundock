// Package projectpath resolves the user's chosen root and verifies directories
// inside it. A selected alias may be valid even though nested links are not.
package projectpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// Resolve an existing path by handle. On Windows a junction need not have
// ModeSymlink, so filepath.EvalSymlinks alone may preserve its alias.
func Resolve(path string) (string, error) {
	if path == "" {
		return "", os.ErrNotExist
	}
	name, err := windows.UTF16PtrFromString(WindowsPath(path))
	if err != nil {
		return "", err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	handle, err := windows.CreateFile(name, 0, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if n < uint32(len(buf)) {
			return dosPath(windows.UTF16ToString(buf[:n])), nil
		}
		buf = make([]uint16, n+1)
	}
}

// Keep the stored/displayed path compatible with Git and user-selected paths.
func dosPath(path string) string {
	if strings.HasPrefix(path, `\\?\UNC\`) {
		return `\\` + path[8:]
	}
	if strings.HasPrefix(path, `\\?\`) && len(path) >= 7 && path[5] == ':' && path[6] == '\\' {
		return path[4:]
	}
	return path
}

// Direct Win32 file reads do not inherit os.Open's long-path conversion.
func WindowsPath(path string) string {
	path = filepath.Clean(path)
	if strings.HasPrefix(path, `\\?\`) {
		return path
	}
	if strings.HasPrefix(path, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(path, `\\`)
	}
	if filepath.IsAbs(path) {
		return `\\?\` + path
	}
	return path
}

func IsLink(info fs.FileInfo) bool {
	if info.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	attributes, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && attributes.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// PinDirectory refuses reparse points and holds a directory without delete
// sharing. A cached path alone cannot guarantee the directory is still ours.
func PinDirectory(path string) (func(), error) {
	before, err := os.Lstat(path)
	if err != nil || IsLink(before) || !before.IsDir() {
		return nil, errors.New("目录无效或经过链接")
	}
	name, err := windows.UTF16PtrFromString(WindowsPath(path))
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, errors.New("无法锁定目录，已保留原目录")
	}
	file := os.NewFile(uintptr(handle), path)
	opened, statErr := file.Stat()
	latest, latestErr := os.Lstat(path)
	if statErr != nil || latestErr != nil || IsLink(opened) || IsLink(latest) || !opened.IsDir() || !os.SameFile(before, opened) || !os.SameFile(latest, opened) {
		file.Close()
		return nil, errors.New("目录在打开期间已被替换")
	}
	return func() { _ = file.Close() }, nil
}
