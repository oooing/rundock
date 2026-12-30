package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/store"
)

func TestWebSocketDisconnectFinishesWithoutFurtherEvents(t *testing.T) {
	s := &Server{Hub: logbus.NewHub()}
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		s.handleWS(w, r)
	}))
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var hello logbus.WSMessage
	if err := conn.ReadJSON(&hello); err != nil || hello.Type != logbus.WSHello {
		t.Fatalf("hello: %v, %v", hello, err)
	}
	conn.Close()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("idle client still subscribed after disconnect")
	}
}

func TestDashboardAndDrawerSubscriptionsAreIndependent(t *testing.T) {
	s := &Server{Hub: logbus.NewHub()}
	server := httptest.NewServer(http.HandlerFunc(s.handleWS))
	defer server.Close()
	type subscription struct {
		query string
		want  logbus.WSType
		id    string
	}
	for _, sub := range []subscription{{"", logbus.WSLog, "a"}, {"?scope=dashboard", logbus.WSStatus, "a"}, {"?logs=b", logbus.WSLog, "b"}} {
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+sub.query, nil)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var got logbus.WSMessage
		if err := conn.ReadJSON(&got); err != nil || got.Type != logbus.WSHello {
			t.Fatalf("hello %v", err)
		}
		s.Hub.BroadcastLog("a", &store.LogEntry{ID: 1})
		s.Hub.BroadcastStatus("a", "first", "starting", "running")
		s.Hub.BroadcastLog("b", &store.LogEntry{ID: 2})
		if err := conn.ReadJSON(&got); err != nil || got.Type != sub.want || got.App != sub.id {
			t.Fatalf("subscription %+v returned %+v (%v)", sub, got, err)
		}
		conn.Close()
	}
}
