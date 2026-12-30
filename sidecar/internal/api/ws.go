package api

import (
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"github.com/launcher-sidecar/internal/logbus"
)

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin:     s.trustedOrigin,
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrader 已返回 HTTP 错误。
	}
	defer conn.Close()
	// A legacy /ws client still receives all event types.
	var accept func(logbus.WSMessage) bool
	if appID := r.URL.Query().Get("logs"); appID != "" {
		accept = func(m logbus.WSMessage) bool { return m.Type == logbus.WSLog && m.App == appID }
	} else if r.URL.Query().Get("scope") == "dashboard" {
		accept = func(m logbus.WSMessage) bool { return m.Type != logbus.WSLog && m.Type != logbus.WSEvent }
	}
	messages, unregister := s.Hub.Subscribe(accept)
	defer unregister()

	// 先完成订阅再发 hello，保证刷新快照期间的状态变化已排队。
	const writeTimeout = 5 * time.Second
	conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := conn.WriteJSON(logbus.WSMessage{Type: logbus.WSHello, Time: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		return
	}

	disconnected := make(chan struct{})
	go func() {
		defer close(disconnected)
		conn.SetReadLimit(4096)
		for {
			if _, _, err := conn.NextReader(); err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-disconnected:
			return
		case msg, ok := <-messages:
			if !ok {
				return
			}
			conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		}
	}
}
