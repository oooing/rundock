package recovery

import (
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/store"
)

// Observation is read-only. Detecting a surviving process never invents a
// managed run, reattaches old log pipes, or grants permission to terminate it.
type Observation struct {
	OpenURL       string              `json:"-"`
	State         string              `json:"state"` // clear, checking, unknown, running, conflict, reserved
	Message       string              `json:"message,omitempty"`
	PID           int                 `json:"pid,omitempty"`
	Services      []*store.AppService `json:"-"`
	Conflicts     []Conflict          `json:"conflicts,omitempty"`
	ReservedPorts []int               `json:"reservedPorts,omitempty"`
}

type RuntimeSnapshot struct {
	Processes      []Process
	Listeners      []probe.PortListener
	ReservedRanges []PortRange
	Projects       []*store.App
	ManagedRoots   []ProcessOwner
	LauncherPID    int
	index          *runtimeIndex
}

func ReadRuntimeSnapshot() (RuntimeSnapshot, error) {
	processes, err := Snapshot()
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	listeners, err := probe.SnapshotListenersChecked()
	for i := range processes {
		if !SameProcess(processes[i]) {
			processes[i].Created = ""
		}
	}
	return RuntimeSnapshot{Processes: processes, Listeners: listeners, ReservedRanges: ReadExcludedRanges()}, err
}

func samePath(a, b string) bool {
	return filepath.IsAbs(a) && filepath.IsAbs(b) && strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func SameProject(a, b string) bool { return samePath(a, b) }

// InspectRuntime requires process evidence as well as port evidence. Unknown
// port owners block a start; an unrelated process on the same port is never
// accepted as this project. Parent links also validate process creation order.
func InspectRuntime(a *store.App, known []*store.AppService, snapshot RuntimeSnapshot) Observation {
	return snapshot.Observe(a).WithServices(a, known)
}

// Observe uses current launch declarations, never last-run addresses, for
// determining ownership. Historical labels are applied to response copies.
func (snapshot RuntimeSnapshot) Observe(a *store.App) Observation {
	idx := snapshot.forProject(a)
	entry, ok := idx.entries[a]
	if !ok {
		// An edited configuration may share the old folder or file name.
		entry = readEntry(a)
	}
	return snapshot.observe(a, idx, entry)
}

// ObserveBindings is used when launch checks already parsed this script.
func (snapshot RuntimeSnapshot) ObserveBindings(a *store.App, bindings []PortBinding) Observation {
	idx := snapshot.forProject(a)
	return snapshot.observe(a, idx, entryInfo{bindings: bindings, openURL: idx.entries[a].openURL})
}

func (snapshot RuntimeSnapshot) observe(a *store.App, idx *runtimeIndex, entry entryInfo) Observation {
	bindings := entry.bindings
	result := Observation{State: "clear", Services: []*store.AppService{}}
	byPID := idx.byPID
	belongs := func(pid int) bool { return idx.belongs(a, pid, snapshot.LauncherPID) }
	ports := map[int]bool{}
	// PortHints can include outbound dependencies, while saved services and
	// LastURL describe earlier runs. Only current script declarations and the
	// explicit HealthURL are evidence of ports the next run must bind.
	for _, binding := range bindings {
		ports[binding.Port] = true
	}
	seen := map[int]bool{}
	conflictsSeen := map[[2]int]bool{}
	for _, listener := range snapshot.Listeners {
		if belongs(listener.PID) && !nonServiceTool(byPID[listener.PID]) && (!sharedPortProxy(byPID[listener.PID]) || ports[listener.Port]) {
			if seen[listener.Port] {
				continue
			}
			seen[listener.Port] = true
			if result.PID == 0 {
				result.PID = listener.PID
			}
			svc := &store.AppService{ID: fmt.Sprintf("observed-%s-%d", a.ID, listener.Port), AppID: a.ID, Port: listener.Port, Role: "unknown", RoleSource: "auto", Health: "unknown"}
			result.Services = append(result.Services, svc)
		} else if ports[listener.Port] && BindingsConflict(bindings, listener) {
			key := [2]int{listener.Port, listener.PID}
			if conflictsSeen[key] {
				continue
			}
			conflictsSeen[key] = true
			p := byPID[listener.PID]
			result.Conflicts = append(result.Conflicts, Conflict{Port: listener.Port, PID: listener.PID, Name: filepath.Base(p.Executable)})
		}
	}
	// Also catch a still-running entry script before it opens any port. Editors
	// and terminals merely mentioning the project folder are not enough.
	if result.PID == 0 {
		for _, pid := range idx.entry[idx.roots.resolve(canonicalPath(a.EntryScript))] {
			if belongs(pid) {
				result.PID = pid
				break
			}
		}
	}
	sort.Slice(result.Services, func(i, j int) bool { return result.Services[i].Port < result.Services[j].Port })
	sort.Slice(result.Conflicts, func(i, j int) bool {
		if result.Conflicts[i].Port == result.Conflicts[j].Port {
			return result.Conflicts[i].PID < result.Conflicts[j].PID
		}
		return result.Conflicts[i].Port < result.Conflicts[j].Port
	})
	reservedSeen := map[int]bool{}
	for _, binding := range bindings {
		listening := false
		for _, l := range snapshot.Listeners {
			if ListenerConflicts(binding, l) {
				listening = true
				break
			}
		}
		if !listening && !reservedSeen[binding.Port] && BindingExcluded(binding, snapshot.ReservedRanges) {
			result.ReservedPorts = append(result.ReservedPorts, binding.Port)
			reservedSeen[binding.Port] = true
		}
	}
	sort.Ints(result.ReservedPorts)
	switch {
	case result.PID != 0:
		result.OpenURL = entry.openURL
		result.State, result.Message = "running", "项目在外部启动，当前仅监测；可点击重启核验进程归属，确认后重新启动。"
	case len(result.Conflicts) > 0:
		result.State, result.Message = "conflict", "项目端口已被其他程序占用，可查看占用程序并处理。"
	case len(result.ReservedPorts) > 0:
		result.State, result.Message = "reserved", "项目端口被 Windows 保留，关闭应用程序无法释放，请调整项目端口配置。"
	}
	if result.State == "clear" {
		for _, binding := range bindings {
			for _, listener := range snapshot.Listeners {
				if PotentialDualStack(binding, listener) {
					result.State, result.Message = "unknown", "端口可能被 IPv6 双栈程序占用，请重新检查端口。"
				}
			}
		}
	}
	return result
}

func (o Observation) WithServices(a *store.App, known []*store.AppService) Observation {
	if len(o.Services) == 0 {
		return o
	}
	previous := make(map[int]*store.AppService, len(known))
	for _, svc := range known {
		previous[svc.Port] = svc
	}
	services := make([]*store.AppService, 0, len(o.Services))
	for _, source := range o.Services {
		svc := *source
		if old := previous[svc.Port]; old != nil {
			svc.URL, svc.Role, svc.RoleSource = old.URL, old.Role, old.RoleSource
		}
		for _, link := range []string{a.LastURL, a.HealthURL} {
			if svc.URL != "" || link == "" {
				continue
			}
			if u, err := url.Parse(link); err == nil && u.Port() == strconv.Itoa(svc.Port) {
				svc.URL = link
			}
		}
		services = append(services, &svc)
	}
	o.Services = services
	return o
}
