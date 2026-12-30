package recovery

import (
	"os"
	"path/filepath"
	"strings"
)

// DirectWorkerEntry is deliberately narrower than observation ownership. A
// project path passed as data to an editor, shell, eval or shared tool cannot
// authorize closing that process. Accept an explicit worker script, or module
// execution by an interpreter physically inside the project. A global Python
// interpreter mentioning a project or module is not sufficient evidence.
func DirectWorkerEntry(p Process, root string) string {
	if SameProject(root, filepath.Dir(root)) {
		return ""
	}
	entry := directWorkerScript(p)
	if entry != "" && Inside(root, entry) {
		return entry
	}
	if p.PID <= 4 || p.Created == "" || !Inside(root, p.Executable) {
		return ""
	}
	name := strings.ToLower(filepath.Base(p.Executable))
	if name != "python.exe" && name != "pythonw.exe" {
		return ""
	}
	args := commandArgs(p.CommandLine)
	if len(args) < 3 || !samePath(args[0], p.Executable) {
		return ""
	}
	i := 1
	if args[i] == "-u" {
		i++
	}
	if i+1 >= len(args) || args[i] != "-m" {
		return ""
	}
	module := args[i+1]
	for _, part := range strings.Split(module, ".") {
		if part == "" {
			return ""
		}
		for index, char := range part {
			if char != '_' && !(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') && !(index > 0 && char >= '0' && char <= '9') {
				return ""
			}
		}
	}
	// Report the known executable and module, not an assumed module file path.
	// Windows venv redirectors spawn a base-interpreter child; restartTree must
	// still validate the full descendant tree and the detached parent's identity.
	return p.Executable + " -m " + module
}

func directWorkerScript(p Process) string {
	return workerScript(p, commandArgs(p.CommandLine))
}

func workerScript(p Process, args []string) string {
	if p.PID <= 4 || p.Created == "" || p.Executable == "" {
		return ""
	}
	if len(args) < 2 {
		return ""
	}
	i := 1
	switch strings.ToLower(filepath.Base(p.Executable)) {
	case "node.exe":
		// Flags before the script can inject loaders/eval; leave those to the
		// original launcher instead of guessing which argument executes.
		if strings.HasPrefix(args[i], "-") {
			return ""
		}
		if ext := strings.ToLower(filepath.Ext(args[i])); ext != ".js" && ext != ".mjs" && ext != ".cjs" {
			return ""
		}
	case "python.exe", "pythonw.exe":
		if args[i] == "-u" {
			i++
		}
		if i >= len(args) || strings.ToLower(filepath.Ext(args[i])) != ".py" {
			return ""
		}
	default:
		return ""
	}
	if !filepath.IsAbs(args[i]) {
		return ""
	}
	return args[i]
}

// Console hosts close themselves when their clients exit. They are not project
// workers and must not be force-terminated (other clients may share a console).
func IsConsoleHost(p Process) bool {
	return samePath(p.Executable, filepath.Join(os.Getenv("SystemRoot"), "System32", "conhost.exe"))
}

// A folder mentioned by an editor is not a launch identity. Only a dedicated
// script interpreter executing the exact registered entry may own a restart.
func IsEntryProcess(p Process, entry string) bool {
	return samePath(p.Executable, entry) || samePath(interpreterEntry(p, commandArgs(p.CommandLine)), entry)
}

func interpreterEntry(p Process, args []string) string {
	for i := 1; i+1 < len(args); i++ {
		arg := strings.ToLower(args[i])
		switch strings.ToLower(filepath.Base(p.Executable)) {
		case "cmd.exe":
			if arg == "/c" || arg == "/k" {
				if arg != "/c" {
					return ""
				}
				for _, extra := range args[i+2:] {
					if strings.ContainsAny(extra, "&|<>\r\n") {
						return ""
					}
				}
				return args[i+1]
			}
		case "powershell.exe", "pwsh.exe":
			switch arg {
			case "-command", "-c", "-encodedcommand", "-enc", "-commandwithargs":
				return ""
			case "-file":
				return args[i+1]
			}
		default:
			return ""
		}
	}
	return ""
}

// Shared GUI applications opened by a startup script must never be included in
// its restart. Unknown external executables require manual handling, not a guess.
func IsProjectWorker(p Process, root string) bool {
	// A known script outside the project is not made safe by ancestry alone,
	// even when its project was never registered in RunDock. Shared/global
	// tools without local script evidence must be stopped by their launcher.
	if entry := directWorkerScript(p); entry != "" && !Inside(root, entry) {
		return false
	}
	if Inside(root, p.Executable) {
		return true
	}
	switch strings.ToLower(filepath.Base(p.Executable)) {
	case "cmd.exe", "powershell.exe", "pwsh.exe", "node.exe", "python.exe", "pythonw.exe", "java.exe", "dotnet.exe", "go.exe", "cargo.exe", "rustc.exe", "conhost.exe":
		return true
	}
	return false
}
