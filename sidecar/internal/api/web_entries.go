package api

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/recovery"
	"github.com/launcher-sidecar/internal/store"
)

type webEntryCache struct {
	mu      sync.Mutex
	items   map[string]*webEntryCheck
	pending []func()
	workers int
	ctx     context.Context
	cancel  context.CancelFunc
	done    sync.WaitGroup
}
type webEntryCheck struct {
	result  probe.WebEntry
	expires time.Time
	busy    bool
}

func newWebEntryCache() *webEntryCache {
	ctx, cancel := context.WithCancel(context.Background())
	return &webEntryCache{items: map[string]*webEntryCheck{}, ctx: ctx, cancel: cancel}
}

func (c *webEntryCache) close() {
	c.mu.Lock()
	c.cancel()
	c.pending = nil
	c.mu.Unlock()
	c.done.Wait()
}

// Each distinct candidate has at most one pending check. Workers stop when
// the queue empties; slow services cannot starve later cards on every scan.
func (c *webEntryCache) drain() {
	defer c.done.Done()
	for {
		c.mu.Lock()
		if len(c.pending) == 0 {
			c.workers--
			c.mu.Unlock()
			return
		}
		next := c.pending[0]
		c.pending[0] = nil
		c.pending = c.pending[1:]
		c.mu.Unlock()
		next()
	}
}

// Rendering never performs network I/O. Bounded, deduplicated background checks
// expire, retry slow startups and are scoped to the app/run/process/candidate.
func (c *webEntryCache) inspect(key, raw string, changed func()) probe.WebEntry {
	return c.inspectOwned(key, raw, nil, changed)
}

func (c *webEntryCache) inspectOwned(key, raw string, owns func() bool, changed func()) probe.WebEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	entry := c.items[key]
	if entry == nil {
		for k, v := range c.items {
			if !v.busy && now.Sub(v.expires) > time.Minute {
				delete(c.items, k)
			}
		}
		if len(c.items) >= 1024 {
			return probe.WebEntry{State: "checking"}
		}
		entry = &webEntryCheck{result: probe.WebEntry{State: "checking"}}
		c.items[key] = entry
	}
	if !entry.busy && !now.Before(entry.expires) && c.ctx.Err() == nil {
		entry.busy = true
		c.pending = append(c.pending, func() {
			ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
			result := probe.WebEntry{State: "unavailable", Reason: "owner_changed"}
			if owns == nil || owns() {
				result = probe.CheckWebEntry(ctx, raw)
			}
			cancel()
			c.mu.Lock()
			different := entry.result != result
			entry.result, entry.expires, entry.busy = result, time.Now().Add(10*time.Second), false
			c.mu.Unlock()
			if different && changed != nil {
				changed()
			}
		})
		if c.workers < 4 {
			c.workers++
			c.done.Add(1)
			go c.drain()
		}
	}
	// Remember the pending state so even a renewed success notifies the UI.
	if !entry.expires.IsZero() && now.Sub(entry.expires) > 5*time.Second {
		entry.result = probe.WebEntry{State: "checking"}
	}
	return entry.result
}

// Add browser-entry evidence to response copies only. Historical URLs and
// manually assigned roles are candidates, never proof that a page exists.
func (s *Server) applyWebEntries(a *store.App, row map[string]any) {
	if s.webEntries == nil {
		return
	}
	status, _ := row["status"].(string)
	if status != "running" && status != "starting" && status != "degraded" {
		// A stopped or uncertain runtime must not resurrect a historical page.
		row["lastUrl"] = ""
		return
	}
	services, _ := row["services"].([]*store.AppService)
	copies := make([]*store.AppService, 0, len(services))
	for _, svc := range services {
		copy := *svc
		copy.WebURL, copy.WebState, copy.WebReason = "", "", ""
		copies = append(copies, &copy)
	}
	services = copies
	row["services"] = services
	preferred, _ := row["lastUrl"].(string)
	row["lastUrl"] = ""
	key := fmt.Sprintf("%s/%v/%v", a.ID, row["runId"], row["pid"])
	check := func(raw string) probe.WebEntry {
		runID, _ := row["runId"].(string)
		return s.webEntries.inspectOwned(key+"/"+raw, raw, func() bool {
			return s.ownsWebAddress(a, runID, raw)
		}, func() {
			if s.Hub != nil {
				s.Hub.BroadcastStatus(a.ID, "", "", "")
			}
		})
	}
	ordered := append([]*store.AppService(nil), services...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if (ordered[i].Role == store.RoleFrontend) != (ordered[j].Role == store.RoleFrontend) {
			return ordered[i].Role == store.RoleFrontend
		}
		return ordered[i].Port < ordered[j].Port
	})
	for _, svc := range ordered {
		if svc.HealthReason == "owner_changed" || svc.HealthReason == "listener_missing" {
			svc.WebState, svc.WebReason = "unavailable", svc.HealthReason
			continue
		}
		if svc.Role == store.RoleDatabase {
			continue
		}
		raw := svc.URL
		if raw == "" {
			raw = probe.JoinHostPort("127.0.0.1", svc.Port)
		}
		// Keep an explicitly configured path instead of guessing the root.
		if u, err := url.Parse(preferred); err == nil && probe.LocalWebURL(preferred) && u.Port() == strconv.Itoa(svc.Port) {
			raw = preferred
		}
		result := check(raw)
		// Logs can contain a real app path (e.g. /library) even when the
		// discovered service URL is just its origin. Verify it, never invent it.
		if result.State != "available" && a.LastURL != raw {
			if u, err := url.Parse(a.LastURL); err == nil && probe.LocalWebURL(a.LastURL) && u.Port() == strconv.Itoa(svc.Port) && u.Path != "" && u.Path != "/" {
				if candidate := check(a.LastURL); candidate.State == "available" {
					raw, result = a.LastURL, candidate
				}
			}
		}
		svc.WebState, svc.WebReason = result.State, result.Reason
		if result.State == "available" {
			svc.WebURL = raw
			if svc.StatusScope != "auxiliary" && (row["lastUrl"] == "" || raw == preferred) {
				row["lastUrl"] = raw
			}
		}
	}
}

// A page cache hit only describes a previous HTTP response. Check the current
// listener and process identity before probing it again or opening a browser.
func (s *Server) ownsWebAddress(a *store.App, runID, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !probe.LocalWebURL(raw) {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return false
	}
	if s.Manager == nil {
		return true
	}
	if rt, ok := s.Manager.Registry.Get(a.ID); ok && s.Manager.Registry.IsRunning(a.ID) {
		return rt.RunID == runID && s.Store.HasService(runID, port) && s.Launcher.OwnsListener(rt, port)
	}
	if runID != "" || s.runtimeMonitor == nil {
		return false
	}
	m := s.runtimeMonitor
	m.mu.RLock()
	snapshot, checked, snapshotErr := m.snapshot, m.checked, m.err
	m.mu.RUnlock()
	if snapshotErr != nil || time.Since(checked) > runtimeSnapshotMaxAge {
		return false
	}
	observed := recovery.InspectRuntime(a, nil, snapshot)
	for _, svc := range observed.Services {
		if svc.Port != port {
			continue
		}
		owned := recovery.OwnedProcesses(a, snapshot)
		listeners, err := probe.SnapshotListenersChecked()
		if err != nil {
			return false
		}
		return probe.LocalPortOwned(listeners, port, func(pid int) bool {
			if !owned[pid] {
				return false
			}
			for _, p := range snapshot.Processes {
				if p.PID == pid {
					return recovery.SameProcess(p)
				}
			}
			return false
		})
	}
	return false
}
