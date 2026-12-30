//go:build windows

package probe

import (
	"context"
	"os/exec"
	"syscall"
)

// SystemQuery serializes one kind of read-only OS query. CommandContext can
// cancel a started child, but CreateProcess itself can stall before that.
// Keep its slot until the actual call returns, even if the caller timed out.
type SystemQuery chan struct{}

func (q SystemQuery) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	return q.run(ctx, func() ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		return cmd.Output()
	})
}

func (q SystemQuery) run(ctx context.Context, read func() ([]byte, error)) ([]byte, error) {
	select {
	case q <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var data []byte
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { <-q }()
		if ctx.Err() == nil {
			data, err = read()
		}
	}()
	select {
	case <-done:
		if ctx.Err() == nil {
			return data, err
		}
	case <-ctx.Done():
	}
	return nil, ctx.Err()
}
