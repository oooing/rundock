package launcher

import (
	"strconv"

	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/probe"
)

// Current members remain discoverable after the entry script has exited.
func ownedRunProcesses(rt *app.Runtime) (map[int]uint64, bool, error) {
	if h := rt.ProcessHandle; h != nil {
		members, supported, err := h.Members()
		if supported {
			return members, true, err
		}
	}
	members := collectProcessIdentities(rt.RootPID)
	if rt.RootCreated != "" {
		created, _ := strconv.ParseUint(rt.RootCreated, 10, 64)
		if members[rt.RootPID] != created {
			return nil, false, nil
		}
	}
	return members, false, nil
}

// OwnsListener verifies the live process group again before an asynchronous
// probe or an explicit open. A stored service alone never grants ownership.
func (l *Launcher) OwnsListener(rt *app.Runtime, port int) bool {
	if current, ok := l.Manager.Registry.Get(rt.AppID); !ok || current != rt || rt.GetStatus() == app.StatusStopping {
		return false
	}
	list, err := probe.SnapshotListenersChecked()
	if err != nil {
		return false
	}
	members, authoritative, err := ownedRunProcesses(rt)
	if err != nil {
		return false
	}
	if authoritative && l.FilterServiceProcesses != nil {
		members = l.FilterServiceProcesses(rt.AppID, members)
	}
	return probe.LocalPortOwned(list, port, func(pid int) bool {
		_, ok := members[pid]
		return ok
	})
}
