package recovery

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/store"
)

// Keep unrelated processes and listeners fixed as the dashboard grows. Include
// preparing a fresh snapshot in every round, not just reading its cached views.
func BenchmarkRuntimeOwnership(b *testing.B) {
	const executable = `C:\Program Files\FixtureTools\node.exe`
	var snapshot RuntimeSnapshot
	for i := 0; i < 800; i++ {
		pid := 50000 + i
		snapshot.Processes = append(snapshot.Processes, Process{
			PID: pid, Created: strconv.Itoa(pid), Executable: executable,
			CommandLine: fmt.Sprintf("\"%s\" \"C:\\demo\\worker-%d\\index.js\" --demo", executable, pid),
		})
		if i%16 == 0 {
			port := 30000 + i
			snapshot.Listeners = append(snapshot.Listeners, probe.PortListener{
				PID: pid, Addr: "127.0.0.1:" + strconv.Itoa(port), Port: port,
			})
		}
	}
	root := b.TempDir()
	for i := 0; i < 100; i++ {
		name := fmt.Sprintf("card-%03d", i)
		cwd := filepath.Join(root, name)
		if err := os.Mkdir(cwd, 0700); err != nil {
			b.Fatal(err)
		}
		entry := filepath.Join(cwd, "start.cmd")
		if err := os.WriteFile(entry, []byte("@echo off\r\nnode \"%~dp0main.cjs\"\r\n"), 0600); err != nil {
			b.Fatal(err)
		}
		snapshot.Projects = append(snapshot.Projects, &store.App{
			ID: name, Name: name, Cwd: cwd, EntryScript: entry, AdapterType: "batch",
		})
	}
	for _, count := range []int{6, 18, 36, 100} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			input := snapshot
			input.Projects = snapshot.Projects[:count]
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				round := PrepareSnapshot(input)
				for _, project := range round.Projects {
					if state := InspectRuntime(project, nil, round).State; state != "clear" {
						b.Fatalf("unrelated listeners changed %s to %s", project.ID, state)
					}
				}
			}
		})
	}
}
