//go:build !windows

package publisher

import (
	"os"
	"syscall"
)

func lockScratchFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
