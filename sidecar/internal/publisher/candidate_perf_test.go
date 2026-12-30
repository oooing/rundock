package publisher

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/launcher-sidecar/internal/releaseconfig"
)

// A release can contain many tiny files alongside large binary assets. The
// scan must digest all bytes without retaining the assets as source text.
func BenchmarkCandidateScan(b *testing.B) {
	root := b.TempDir()
	write := func(name string, data []byte) {
		b.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			b.Fatal(err)
		}
	}
	var selected []string
	for i := 0; i < 100; i++ {
		name := fmt.Sprintf("file%03d.txt", i)
		write(name, []byte("sample\r\n"))
		selected = append(selected, name)
	}
	asset := make([]byte, 8<<20)
	for i := 0; i < 4; i++ {
		write(fmt.Sprintf("asset%03d.bin", i), asset)
	}
	candidate := &releaseCandidate{Work: root, HeadSHA: "fixture", TreeHash: "snapshot"}
	cfg := &releaseconfig.Config{}
	req := CandidateRequest{Intent: IntentFormal}
	files := selectedSet(selected)
	var previous string
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		scan, err := scanCandidate(context.Background(), candidate, files, false)
		if err != nil {
			b.Fatal(err)
		}
		digest, err := candidateFingerprint(candidate.HeadSHA, selected, req, cfg, candidate.TreeHash, scan)
		if err != nil {
			b.Fatal(err)
		}
		if len(candidate.FileDigests) != 104 || digest == "" || (i > 0 && digest != previous) {
			b.Fatal("incomplete or unstable candidate")
		}
		previous = digest
	}
}
