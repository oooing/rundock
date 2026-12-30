// Package app 维护运行态：状态机、内存运行时表、与 store 的同步。
// 一个 App 在磁盘上是配置，启动后产生一个 Runtime（含进程句柄、当前 run、日志总线等）。
package app

import (
	"log"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/store"
)

// Status 枚举。
const (
	StatusStarting = "starting"
	StatusRunning  = "running"
	StatusDegraded = "degraded"
	StatusStopped  = "stopped"
	StatusFailed   = "failed"
	StatusStopping = "stopping"
)

// Runtime 描述一个 App 当前的运行态。仅存在于内存，进程退出或重启时更新。
type Runtime struct {
	AppID         string
	RunID         string
	PID           int
	RootPID       int
	RootCreated   string // Native creation identity captured when this run is spawned.
	Status        string
	StartedAt     time.Time
	TemporaryPort *store.TemporaryPort // Immutable metadata for this run only.
	OpenURL       string               // The open-page directive at launch, before any script edits.

	// An interface keeps the registry independent of native process handles.
	ProcessHandle interface {
		Members() (map[int]uint64, bool, error)
	}

	mu            sync.Mutex
	statusPending bool // A live status changed while the database was unavailable.
}

func (r *Runtime) SetStatus(s string) {
	r.mu.Lock()
	r.Status = s
	r.mu.Unlock()
}

func (r *Runtime) GetStatus() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Status
}

// Registry 维护 appID -> *Runtime 的内存映射。并发安全。
type Registry struct {
	mu       sync.RWMutex
	runtimes map[string]*Runtime
}

func NewRegistry() *Registry {
	return &Registry{runtimes: map[string]*Runtime{}}
}

// Set 记录某 app 的运行态。
func (rg *Registry) Set(appID string, r *Runtime) {
	rg.mu.Lock()
	rg.runtimes[appID] = r
	rg.mu.Unlock()
}

// Get 读取。
func (rg *Registry) Get(appID string) (*Runtime, bool) {
	rg.mu.RLock()
	defer rg.mu.RUnlock()
	r, ok := rg.runtimes[appID]
	return r, ok
}

// Remove clears an explicit registry entry outside an active run.
func (rg *Registry) Remove(appID string) {
	rg.mu.Lock()
	delete(rg.runtimes, appID)
	rg.mu.Unlock()
}

// RemoveCurrent 仅移除本轮运行，旧进程的清理不能覆盖重启后的新实例。
func (rg *Registry) RemoveCurrent(rt *Runtime) {
	rg.mu.Lock()
	if rg.runtimes[rt.AppID] == rt {
		delete(rg.runtimes, rt.AppID)
	}
	rg.mu.Unlock()
}

// All 返回当前所有运行态的快照。
func (rg *Registry) All() []*Runtime {
	rg.mu.RLock()
	defer rg.mu.RUnlock()
	out := make([]*Runtime, 0, len(rg.runtimes))
	for _, r := range rg.runtimes {
		out = append(out, r)
	}
	return out
}

// IsRunning 是否处于活跃状态（starting/running/degraded/stopping）。
func (rg *Registry) IsRunning(appID string) bool {
	r, ok := rg.Get(appID)
	if !ok {
		return false
	}
	s := r.GetStatus()
	return s == StatusStarting || s == StatusRunning || s == StatusDegraded || s == StatusStopping
}

// Manager 组合 store 与 registry，提供状态变更的统一入口（同时落库 + 推事件）。
type Manager struct {
	Store    *store.Store
	Registry *Registry
	// OnStatus 变更状态时的回调（由 api 层注入，用于 WS 推送）。可为 nil。
	OnStatus func(appID, runID, old, new string)
	OnExit   func(appID string)
}

func NewManager(s *store.Store) *Manager {
	return &Manager{Store: s, Registry: NewRegistry()}
}

// Transition serializes state, persistence and terminal checks for one run.
// Only the stop owner may finish or undo a stop already in progress.
func (m *Manager) Transition(rt *Runtime, status string, exitCode *int) bool {
	return m.transition(rt, status, exitCode, false)
}

func (m *Manager) FinishStop(rt *Runtime, status string, exitCode *int) bool {
	return m.transition(rt, status, exitCode, true)
}

// Retry only this run's current value. Never queue old transitions or emit a
// second status event. Stop and exit retain ownership of their final write.
func (m *Manager) RetryPendingStatus(rt *Runtime) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !rt.statusPending {
		return
	}
	if current, ok := m.Registry.Get(rt.AppID); ok && current != rt {
		return
	}
	rt.statusPending = m.Store.RecordRunStatus(rt.AppID, rt.RunID, rt.Status, nil) != nil
}

func (m *Manager) transition(rt *Runtime, status string, exitCode *int, finishingStop bool) bool {
	rt.mu.Lock()
	old := rt.Status
	if old == status || old == StatusStopped || old == StatusFailed || (old == StatusStopping) != finishingStop {
		rt.mu.Unlock()
		return false
	}
	if current, ok := m.Registry.Get(rt.AppID); ok && current != rt {
		rt.mu.Unlock()
		return false
	}
	err := m.Store.RecordRunStatus(rt.AppID, rt.RunID, status, exitCode)
	rt.statusPending = err != nil && (status == StatusStarting || status == StatusRunning || status == StatusDegraded)
	if err != nil {
		// An I/O error must not leave an exited process under active control.
		log.Printf("[runtime] persist run %s status %s: %v", rt.RunID, status, err)
	}
	if (status == StatusStopped || status == StatusFailed) && m.OnExit != nil {
		m.OnExit(rt.AppID)
	}
	rt.Status = status
	rt.mu.Unlock()
	if m.OnStatus != nil {
		m.OnStatus(rt.AppID, rt.RunID, old, status)
	}
	return true
}
