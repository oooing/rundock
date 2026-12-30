package recovery

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/launcher-sidecar/internal/entry"
	"github.com/launcher-sidecar/internal/importer"
	"github.com/launcher-sidecar/internal/projectpath"
	"github.com/launcher-sidecar/internal/store"
)

// Older imports can have a working directory inferred from an enclosing repo.
// When an explicit Node launch target proves a narrower bundle, constrain only
// runtime attribution; do not rewrite the saved startup configuration.
func runtimeProjectScope(a *store.App, target string) string {
	if target == "" || !filepath.IsAbs(a.EntryScript) || !Inside(a.Cwd, target) {
		return a.Cwd
	}
	root := filepath.Dir(a.EntryScript)
	for Inside(a.Cwd, root) && !SameProject(root, a.Cwd) {
		if Inside(root, target) {
			return root
		}
		parent := filepath.Dir(root)
		if parent == root {
			break
		}
		root = parent
	}
	return a.Cwd
}

func validParentCreation(child, parent string) bool {
	c, ce := strconv.ParseUint(child, 10, 64)
	p, pe := strconv.ParseUint(parent, 10, 64)
	return ce == nil && pe == nil && c > 0 && p > 0 && p <= c
}

// A managed launch is identified by PID AND native creation time. PIDs alone
// must never assign a later, unrelated process to an old run.
type ProcessOwner struct {
	AppID   string
	PID     int
	Created string
	// An inherited Job member can be a nested project's worker. A directly
	// managed root remains authoritative over shared executable paths.
	Inherited bool
}

// RuntimeIndex is immutable after construction. Each system snapshot owns its
// index; neither process identities nor script scopes survive a new scan.
type runtimeIndex struct {
	byPID    map[int]Process
	managed  map[int]ProcessOwner
	scope    map[projectPath]string
	entries  map[*store.App]entryInfo
	commands map[int]string
	direct   map[int]string
	entry    map[string][]int
	roots    projectRoots
}

type projectPath struct{ cwd, entry string }

// Derived metadata only. The file contents live for one pass, and the
// current launch configuration always gets its own validated bindings.
func readEntry(a *store.App) entryInfo {
	text, _ := entry.ReadText(a.EntryScript)
	d, _ := importer.ParseDirectives(text)
	return entryInfo{target: importer.EntryLaunchTargetIn(a.EntryScript, text), openURL: d.OpenURL, bindings: EntryBindings(a, text, d)}
}

type entryInfo struct {
	target, openURL string
	bindings        []PortBinding
}

func canonicalPath(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	return strings.ToLower(filepath.Clean(path))
}

// Project matches can include a shared parent and a narrower worker folder.
// Unrelated matches are ambiguous and must never grant either project control.
const ambiguousProject = "?"

func combineRoot(a, b string) string {
	switch {
	case a == "" || a == b:
		return b
	case b == "":
		return a
	case Inside(a, b):
		return b
	case Inside(b, a):
		return a
	default:
		return ambiguousProject
	}
}

// Only follow aliases declared by a project. Process arguments can point
// anywhere, so matching them must remain an in-memory operation.
type projectRoots struct {
	physical map[string]bool
	aliases  map[string]string
}

func physicalRoot(path string) string {
	root := canonicalPath(path)
	if root == "" {
		return ""
	}
	if resolved, err := projectpath.Resolve(path); err == nil {
		return canonicalPath(resolved)
	}
	return root
}

func (roots projectRoots) add(path string) string {
	alias := canonicalPath(path)
	root := physicalRoot(path)
	if root == "" || filepath.Dir(root) == root {
		return ""
	}
	roots.physical[root] = true
	if alias != root {
		roots.aliases[alias] = root
	}
	return root
}

// Translate before selecting the nearest parent. A child registered by its
// physical path must still win when the command uses its parent's alias.
func (roots projectRoots) resolve(path string) string {
	if len(roots.aliases) == 0 {
		return path
	}
	for dir := path; dir != ""; {
		if target := roots.aliases[dir]; target != "" {
			return filepath.Join(target, path[len(dir):])
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return path
}

func (roots projectRoots) closest(path string) string {
	for dir := roots.resolve(path); dir != ""; {
		if roots.physical[dir] {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// PrepareSnapshot parses each command line and resolves each registered
// project boundary once, independent of how many cards consume the result.
func PrepareSnapshot(s RuntimeSnapshot) RuntimeSnapshot {
	idx := &runtimeIndex{
		byPID:    make(map[int]Process, len(s.Processes)),
		managed:  map[int]ProcessOwner{},
		scope:    map[projectPath]string{},
		entries:  map[*store.App]entryInfo{},
		commands: map[int]string{},
		direct:   map[int]string{},
		entry:    map[string][]int{},
	}
	roots := projectRoots{physical: map[string]bool{}, aliases: map[string]string{}}
	idx.roots = roots
	for _, a := range s.Projects {
		if a == nil {
			continue
		}
		entry := readEntry(a)
		idx.entries[a] = entry
		scope := runtimeProjectScope(a, entry.target)
		idx.scope[projectPath{a.Cwd, a.EntryScript}] = roots.add(scope)
	}
	for _, p := range s.Processes {
		idx.byPID[p.PID] = p
		if p.PID <= 4 || p.Created == "" || p.Executable == "" {
			continue
		}
		args := commandArgs(p.CommandLine)
		for _, arg := range args {
			root := roots.closest(canonicalPath(arg))
			if root != "" {
				idx.commands[p.PID] = combineRoot(idx.commands[p.PID], root)
			}
		}
		exe := canonicalPath(p.Executable)
		idx.direct[p.PID] = combineRoot(idx.commands[p.PID], roots.closest(exe))
		for _, entry := range []string{exe, canonicalPath(interpreterEntry(p, args)), canonicalPath(workerScript(p, args))} {
			if entry != "" {
				key := roots.resolve(entry)
				idx.entry[key] = append(idx.entry[key], p.PID)
			}
		}
	}
	for _, owner := range s.ManagedRoots {
		if owner.Created != "" && owner.Created == idx.byPID[owner.PID].Created {
			// A nested worker can belong to an outer Job as well. A managed
			// root always outranks an inherited relationship, in any order.
			if prev, ok := idx.managed[owner.PID]; !ok || !owner.Inherited || prev.Inherited {
				idx.managed[owner.PID] = owner
			}
		}
	}
	s.index = idx
	return s
}

func (s RuntimeSnapshot) forProject(a *store.App) *runtimeIndex {
	key := projectPath{a.Cwd, a.EntryScript}
	if s.index != nil {
		if _, ok := s.index.scope[key]; ok {
			return s.index
		}
	}
	// Fresh imports, edited paths and ad hoc launch plans may not be in
	// the published snapshot. Never mutate the slice shared with its readers.
	s.Projects = append(append([]*store.App(nil), s.Projects...), a)
	return PrepareSnapshot(s).index
}

// OwnedProcesses exposes the same boundary to restart plans, including
// descendants without listening ports.
func OwnedProcesses(a *store.App, snapshot RuntimeSnapshot) map[int]bool {
	idx := snapshot.forProject(a)
	owned := map[int]bool{}
	for _, p := range snapshot.Processes {
		if idx.belongs(a, p.PID, snapshot.LauncherPID) {
			owned[p.PID] = true
		}
	}
	return owned
}

func (idx *runtimeIndex) belongs(a *store.App, pid, launcherPID int) bool {
	root := idx.scope[projectPath{a.Cwd, a.EntryScript}]
	var inherited, fallback string
	for current, depth := pid, 0; current > 4 && depth < len(idx.byPID); depth++ {
		p, ok := idx.byPID[current]
		if !ok || p.Created == "" || p.Executable == "" || current == launcherPID && current != pid {
			break
		}
		owner, managed := idx.managed[current]
		if managed && !owner.Inherited {
			return owner.AppID == a.ID
		}
		if command := idx.commands[current]; command != "" {
			return command == root
		}
		if managed && inherited == "" {
			inherited = owner.AppID
		}
		if fallback == "" {
			fallback = idx.direct[current]
		}
		parent, ok := idx.byPID[p.ParentPID]
		if !ok || !validParentCreation(p.Created, parent.Created) || p.PID == p.ParentPID {
			break
		}
		current = p.ParentPID
	}
	if inherited != "" {
		return inherited == a.ID
	}
	return fallback != "" && fallback == root
}
