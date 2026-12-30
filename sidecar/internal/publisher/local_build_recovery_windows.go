package publisher

import "github.com/launcher-sidecar/internal/projectpath"

func lockRecoveryDirectory(path string) (func(), error) { return projectpath.PinDirectory(path) }
