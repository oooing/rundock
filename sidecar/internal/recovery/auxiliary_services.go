package recovery

import (
	"path/filepath"
	"strconv"
	"strings"
)

// Reading or editing a script is unrelated to serving the project. In
// particular, an editor can have its own local listener for IPC.
func nonServiceTool(p Process) bool {
	switch strings.ToLower(filepath.Base(p.Executable)) {
	case "code.exe", "code - insiders.exe", "cursor.exe", "notepad.exe", "notepad++.exe", "git.exe", "devenv.exe", "sublime_text.exe":
		return true
	}
	return false
}

// A single desktop proxy publishes ports for several independent projects.
// Even a verified parent process cannot establish ownership of every port.
func sharedPortProxy(p Process) bool {
	switch strings.ToLower(filepath.Base(p.Executable)) {
	case "com.docker.backend.exe", "com.docker.proxy.exe", "vpnkit.exe", "wslrelay.exe":
		return true
	}
	return false
}

// Miniflare launches workerd behind its stable public proxy. Its private
// entry socket changes on reload; standalone workerd servers remain required.
func ClassifyServiceProcesses(snapshot RuntimeSnapshot, members map[int]uint64) (auxiliary, shared map[int]bool) {
	auxiliary, shared = map[int]bool{}, map[int]bool{}
	for _, p := range snapshot.Processes {
		if members[p.PID] == 0 || p.Created != strconv.FormatUint(members[p.PID], 10) {
			continue
		}
		if sharedPortProxy(p) {
			shared[p.PID] = true
			continue
		}
		name := strings.ToLower(filepath.Base(p.Executable))
		if name != "workerd.exe" && name != "workerd" {
			continue
		}
		var binary, control, loopback, ephemeralEntry bool
		for _, arg := range commandArgs(p.CommandLine) {
			binary = binary || arg == "--binary"
			control = control || arg == "--control-fd=3"
			loopback = loopback || strings.HasPrefix(arg, "--external-addr=loopback=")
			ephemeralEntry = ephemeralEntry || (strings.HasPrefix(arg, "--socket-addr=entry=") && strings.HasSuffix(arg, ":0"))
		}
		if binary && control && loopback && ephemeralEntry {
			auxiliary[p.PID] = true
		}
	}
	return auxiliary, shared
}
