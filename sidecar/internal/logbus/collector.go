package logbus

import (
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/store"
)

// Collector 绑定到一个 app run，采集其 stdout/stderr 并落库 + 解析事件。
// 每个终端读取批次只提交一次，所有回调均在事务外调用。
type Collector struct {
	AppID string
	RunID string
	store *store.Store
	hub   *Hub // 可为 nil（无订阅者时不广播）

	// OnEvent 在解析出事件时回调（由 launcher 注入，用于触发状态机/URL 识别）。
	OnEvent func(*Collector, Event)

	// OnLog 在日志完成 SQLite 持久化和广播后收到一份副本。它用于把需要
	// 长期保留的错误/性能事件异步写入项目诊断档案；回调不得阻塞日志管道。
	OnLog func(*Collector, string, string, string)

	mu   sync.Mutex
	keep int
	hot  int
}

// NewCollector 创建采集器。
func NewCollector(st *store.Store, hub *Hub, appID, runID string) *Collector {
	keep, err := strconv.Atoi(st.GetSetting("log_retention_per_run", "5000"))
	if err != nil || keep <= 0 {
		keep = 5000
	}
	return &Collector{store: st, hub: hub, AppID: appID, RunID: runID, keep: keep}
}

// OnOutput handles a terminal read in order. A callback may itself log.
func (c *Collector) OnOutput(lines []string) {
	entries := make([]store.LogEntry, 0, len(lines))
	for _, line := range lines {
		if line != "" {
			entries = append(entries, store.LogEntry{Stream: "stdout", Level: InferLevel("stdout", line), Text: line})
		}
	}
	c.persist(entries)
	for i := range entries {
		entry := &entries[i]
		c.notify(entry)
		for _, ev := range ParseLine(entry.Text) {
			c.EmitEvent(ev)
		}
	}
}

// EmitEvent 允许外部（如 probe 的健康检查结果）注入事件。
func (c *Collector) EmitEvent(ev Event) {
	if c.hub != nil {
		c.hub.BroadcastEvent(c.AppID, c.RunID, ev)
	}
	if c.OnEvent != nil {
		c.OnEvent(c, ev)
	}
}

// EmitLog 允许外部写入一条带级别标注的日志（如 sidecar 自身的诊断/提示）。
func (c *Collector) EmitLog(stream, level, text string) {
	if text == "" {
		return
	}
	entries := []store.LogEntry{{Stream: stream, Level: level, Text: text}}
	c.persist(entries)
	c.notify(&entries[0])
}

// Info / Warn / Error / Debug 是 event 流的便捷方法，便于 launcher 写诊断日志。
func (c *Collector) Info(text string)  { c.EmitLog("event", "info", text) }
func (c *Collector) Warn(text string)  { c.EmitLog("event", "warn", text) }
func (c *Collector) Error(text string) { c.EmitLog("event", "error", text) }
func (c *Collector) Debug(text string) { c.EmitLog("event", "debug", text) }

// Only compact this run. Keep a full block between compactions, then
// drain the remainder when the run ends. Never discard on write failure.
func (c *Collector) persist(entries []store.LogEntry) {
	if len(entries) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	for i := range entries {
		entries[i].AppRunID = c.RunID
		entries[i].Ts = ts
	}
	if err := c.store.InsertLogs(c.RunID, entries); err != nil {
		log.Printf("process log write failed for run %s: %v", c.RunID, err)
		for i := range entries {
			entries[i].ID = 0
		}
	} else {
		c.hot += len(entries)
		if c.hot-c.keep >= store.LogBlockSize {
			c.archive()
		}
	}
	if c.hub != nil {
		for i := range entries {
			c.hub.BroadcastLog(c.AppID, &entries[i])
		}
	}
}

func (c *Collector) notify(entry *store.LogEntry) {
	if c.OnLog != nil {
		c.OnLog(c, entry.Stream, entry.Level, entry.Text)
	}
}

func (c *Collector) archive() bool {
	n, err := c.store.ArchiveLogs(c.RunID, c.keep)
	if err != nil {
		log.Printf("log archive postponed for run %s: %v", c.RunID, err)
		return false
	}
	c.hot -= n
	return n > 0
}

func (c *Collector) Finish() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.hot > c.keep && c.archive() {
	}
}
