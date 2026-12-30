package logbus

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/store"
)

// WSType WebSocket 消息类型。
type WSType string

const (
	WSLog        WSType = "app:log"
	WSEvent      WSType = "app:event"
	WSStatus     WSType = "app:status"
	WSURL        WSType = "app:url"
	WSServices   WSType = "app:services" // 多服务状态变更
	WSHello      WSType = "hello"
	WSCloudBuild WSType = "cloud:build"
)

// WSMessage 推给前端的 WebSocket 消息统一信封。
type WSMessage struct {
	Type     WSType              `json:"type"`
	Time     string              `json:"time"`
	App      string              `json:"appId,omitempty"`
	Run      string              `json:"runId,omitempty"`
	Log      *store.LogEntry     `json:"log,omitempty"`
	Event    *Event              `json:"event,omitempty"`
	Status   string              `json:"status,omitempty"`
	Old      string              `json:"old,omitempty"`
	URL      string              `json:"url,omitempty"`
	Ports    []int               `json:"ports,omitempty"`
	Services []*store.AppService `json:"services,omitempty"` // 多服务列表
}

// Hub 串行化注册、非阻塞投递和关闭。订阅者只能读，只有 Hub 能关闭队列。
type Hub struct {
	mu      sync.Mutex
	clients map[chan []byte]func(WSMessage) bool
}

func NewHub() *Hub {
	return &Hub{clients: make(map[chan []byte]func(WSMessage) bool)}
}

func (h *Hub) Register() (<-chan []byte, func()) { return h.Subscribe(nil) }

// Subscribe filters before serialization. Callbacks must be pure, without I/O.
func (h *Hub) Subscribe(accept func(WSMessage) bool) (<-chan []byte, func()) {
	queue := make(chan []byte, 256)
	h.mu.Lock()
	h.clients[queue] = accept
	h.mu.Unlock()
	return queue, func() {
		h.mu.Lock()
		h.removeLocked(queue)
		h.mu.Unlock()
	}
}

func (h *Hub) removeLocked(queue chan []byte) {
	if _, exists := h.clients[queue]; exists {
		delete(h.clients, queue)
		close(queue)
	}
}

// BroadcastLog 广播一条原始日志（必须带 DB id，否则前端按 id 去重会互相覆盖）。
func (h *Hub) BroadcastLog(appID string, entry *store.LogEntry) {
	if entry == nil {
		return
	}
	h.send(WSMessage{Type: WSLog, Time: nowRFC3339(), App: appID, Run: entry.AppRunID, Log: entry})
}

// BroadcastEvent 广播一条结构化事件。
func (h *Hub) BroadcastEvent(appID, runID string, ev Event) {
	ev2 := ev
	h.send(WSMessage{Type: WSEvent, Time: nowRFC3339(), App: appID, Run: runID, Event: &ev2})
}

// BroadcastStatus 广播状态变更。
func (h *Hub) BroadcastStatus(appID, runID, old, new string) {
	h.send(WSMessage{Type: WSStatus, Time: nowRFC3339(), App: appID, Run: runID, Old: old, Status: new})
}

// BroadcastCloudBuild invalidates the alert list; clients fetch persisted,
// acknowledgement-aware alerts rather than recreating dismissed notifications.
func (h *Hub) BroadcastCloudBuild(build *store.CloudBuild) {
	h.send(WSMessage{Type: WSCloudBuild, Time: nowRFC3339(), App: build.AppID, Run: build.ReleaseRunID, Status: build.State})
}

// BroadcastURL 广播识别到的 URL。
func (h *Hub) BroadcastURL(appID, url string, ports []int) {
	h.send(WSMessage{Type: WSURL, Time: nowRFC3339(), App: appID, URL: url, Ports: ports})
}

// BroadcastServices 广播多服务状态（每个端口的健康情况）。
func (h *Hub) BroadcastServices(appID, runID string, services []*store.AppService) {
	h.send(WSMessage{Type: WSServices, Time: nowRFC3339(), App: appID, Run: runID, Services: services})
}

// send 把消息序列化后推给所有客户端。
func (h *Hub) send(msg WSMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var b []byte
	for queue, accept := range h.clients {
		if accept != nil && !accept(msg) {
			continue
		}
		if b == nil {
			var err error
			b, err = json.Marshal(msg)
			if err != nil {
				return
			}
		}
		select {
		case queue <- b:
		default:
			// Filtered clients resync from the DB on hello. Legacy subscribers
			// continue to receive best-effort logs, with priority for status.
			if msg.Type != WSLog || accept != nil {
				h.removeLocked(queue)
			}
		}
	}
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}
