// Package entry reads bounded launcher inputs for import and runtime observation.
package entry

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func IsScript(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat", ".ps1":
		return true
	}
	return false
}

const MaxSize = 1024 * 1024

func ReadScript(path string) (string, error) {
	if !IsScript(path) {
		return "", nil
	}
	return ReadText(path)
}

// Keep the bound even if a script grows or is replaced during a scan.
func ReadText(path string) (string, error) {
	if path == "" {
		return "", os.ErrNotExist
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxSize {
		return "", fmt.Errorf("启动文件无法读取或超过 1 MB，请选择另一个启动文件")
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxSize+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxSize {
		return "", fmt.Errorf("启动文件超过 1 MB，请选择另一个启动文件")
	}
	return string(data), nil
}
