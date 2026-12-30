package api

import "github.com/launcher-sidecar/internal/security"

// hashOf 包装 security.HashFile，便于 handlers 引用。
func hashOf(path string) (string, error) {
	return security.HashFile(path)
}
