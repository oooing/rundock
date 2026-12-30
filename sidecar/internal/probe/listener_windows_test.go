//go:build windows

package probe

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestSystemQueryDoesNotWaitForStalledProcessCreation(t *testing.T) {
	q := make(SystemQuery, 1)
	entered, unblock := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := q.run(ctx, func() ([]byte, error) {
			close(entered)
			<-unblock // CreateProcess, before the command can be canceled.
			return []byte("late"), nil
		})
		done <- err
	}()
	<-entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Error("canceled read returned a result", err)
		}
	case <-time.After(time.Second):
		close(unblock)
		t.Fatal("cancel waited for process creation")
	}
	read := func() ([]byte, error) { return []byte("new"), nil }
	busy, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	data, err := q.run(busy, read)
	close(unblock)
	if !errors.Is(err, context.DeadlineExceeded) || data != nil {
		t.Fatal("a second call ran while the first was stuck", string(data), err)
	}
	retry, finish := context.WithTimeout(context.Background(), time.Second)
	defer finish()
	if data, err = q.run(retry, read); err != nil || string(data) != "new" {
		t.Fatal("returned a stale result or leaked a slot", string(data), err)
	}
}

func TestNativeListenerOwnership(t *testing.T) {
	for _, tc := range []struct {
		network, address string
		family           uintptr
	}{
		{"tcp4", "127.0.0.1:0", windows.AF_INET},
		{"tcp6", "[::1]:0", windows.AF_INET6},
	} {
		t.Run(tc.network, func(t *testing.T) {
			ln, err := net.Listen(tc.network, tc.address)
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			port := ln.Addr().(*net.TCPAddr).Port
			active, err := tcpListeners(tc.family)
			if err != nil {
				t.Fatal(err)
			}
			if !LocalPortOwned(active, port, func(pid int) bool { return pid == os.Getpid() }) {
				t.Fatal("local listener not attributed")
			}
			if !LocalPortOwned(append(active, PortListener{PID: 20, Port: port, Addr: "192.0.2.1:1234"}), port, func(pid int) bool { return pid == os.Getpid() }) {
				t.Fatal("unrelated LAN address removed local ownership")
			}
			other := "[::1]:1234"
			if tc.network == "tcp6" {
				other = "127.0.0.1:1234"
			}
			if LocalPortOwned(append(active, PortListener{PID: 20, Port: port, Addr: other}), port, func(pid int) bool { return pid == os.Getpid() }) {
				t.Fatal("ambiguous service accepted")
			}
		})
	}
	if _, err := parseTCPListeners([]byte{1, 0, 0, 0}, windows.AF_INET); err == nil {
		t.Fatal("accepted truncated listener table")
	}
}
