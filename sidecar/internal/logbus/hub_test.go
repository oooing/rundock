package logbus

import (
	"sync"
	"testing"
)

func TestBroadcastDuringDisconnect(t *testing.T) {
	hub := NewHub()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					hub.BroadcastStatus("a", "run", "starting", "running")
				}
			}
		}()
	}
	for range 5000 {
		_, cancel := hub.Register()
		cancel()
		cancel()
	}
	close(stop)
	wg.Wait()
	if len(hub.clients) != 0 {
		t.Fatal("disconnected clients retained")
	}
}

func TestSlowClientMustResyncWithoutBlockingOthers(t *testing.T) {
	hub := NewHub()
	slow, cancelSlow := hub.Register()
	defer cancelSlow()
	for range cap(slow) {
		hub.BroadcastStatus("a", "run", "starting", "running")
	}
	fast, cancelFast := hub.Register()
	defer cancelFast()
	hub.BroadcastStatus("a", "run", "running", "stopped")
	if len(fast) != 1 || len(hub.clients) != 1 {
		t.Fatal("slow client should disconnect without losing other clients' updates")
	}
	for range cap(slow) {
		<-slow
	}
	if _, open := <-slow; open {
		t.Fatal("dropped status must trigger a reconnect")
	}
}
