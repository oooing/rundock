package publisher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/launcher-sidecar/internal/releaseconfig"
)

func TestPreflightSnapshotPreservesHashesAndClassification(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "src/a.go"), "package src\n")
	writeTestFile(t, filepath.Join(root, "local.bin"), strings.Repeat("data", 600000))
	writeTestFile(t, filepath.Join(root, "renamed.txt"), "new name\n")
	changes := []FileChange{
		{Path: "src/a.go", Status: " M", Tracked: true},
		{Path: "local.bin", Status: "??"},
		{Path: "gone.txt", Status: " D", Tracked: true},
		{Path: "renamed.txt", OldPath: "old.txt", Status: "R ", Tracked: true},
		{Path: "missing.txt", Status: "??"},
	}
	hashes, err := fileHashesContext(context.Background(), root, changes, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacy := map[string]string{}
	for _, change := range changes {
		raw, err := os.ReadFile(filepath.Join(root, change.Path))
		if err != nil {
			legacy[change.Path] = "<missing>"
			continue
		}
		sum := sha256.Sum256(raw)
		legacy[change.Path] = hex.EncodeToString(sum[:])
	}
	if !reflect.DeepEqual(hashes, legacy) {
		t.Fatal("snapshot format changed")
	}
	got := classifyChangesWithHashes(root, changes, nil, hashes)
	for index, change := range changes {
		if want := classifyOne(root, change, nil); !reflect.DeepEqual(got[index], want) {
			t.Fatalf("classification/order differs for %s: %+v / %+v", change.Path, got[index], want)
		}
	}
	if got[2].ContentFingerprint == "<missing>" || got[4].ContentFingerprint != "unreadable:missing.txt" {
		t.Fatal("deletion/missing classification semantics lost")
	}
	if got := fileHashes(root, changes, map[string]bool{"local.bin": true}); len(got) != len(changes)-1 {
		t.Fatal("excluded file hashed")
	}
}

func TestPreflightSnapshotReadsFreshBytesDespiteUnchangedTimestamp(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "source.txt")
	writeTestFile(t, path, "first")
	info, _ := os.Stat(path)
	changes := []FileChange{{Path: "source.txt", Status: " M", Tracked: true}}
	first := statusFingerprint(root, "head", " M source.txt\x00", changes)
	firstHash := fileHashes(root, changes, nil)["source.txt"]
	writeTestFile(t, path, "other")
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	second := statusFingerprint(root, "head", " M source.txt\x00", changes)
	secondHash := fileHashes(root, changes, nil)["source.txt"]
	if first == second || firstHash == secondHash {
		t.Fatal("same-size edit escaped content validation")
	}
}

func TestPreflightSnapshotCancellationAndUnsafePaths(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fileHashesContext(ctx, t.TempDir(), []FileChange{{Path: "a.txt"}}, nil); err != context.Canceled {
		t.Fatalf("cancelled snapshot reported success: %v", err)
	}
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "a.txt"), "inside")
	for _, name := range []string{"../outside.txt", "directory"} {
		if name == "directory" {
			_ = os.Mkdir(filepath.Join(root, name), 0755)
		}
		item := classifyOneWithHash(root, FileChange{Path: name, Status: "??"}, nil, strings.Repeat("a", 64))
		if item.ContentFingerprint == strings.Repeat("a", 64) {
			t.Fatal("cached bytes bypassed path validation")
		}
	}
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(filepath.Join(root, "a.txt"), link); err == nil {
		item := classifyOneWithHash(root, FileChange{Path: "link.txt", Status: "??"}, nil, strings.Repeat("a", 64))
		if item.ContentFingerprint == strings.Repeat("a", 64) {
			t.Fatal("link bypassed path validation")
		}
	}
}

func TestRepositoryOperationBatchPreservesAllMarkers(t *testing.T) {
	svc, repo, cleanup := newReleaseFixture(t)
	defer cleanup()
	if svc.repositoryOperationActive(context.Background(), repo) {
		t.Fatal("clean repository blocked")
	}
	for _, marker := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD", "rebase-merge", "rebase-apply"} {
		markerPath := strings.TrimSpace(runGit(t, repo, "rev-parse", "--git-path", marker))
		if !filepath.IsAbs(markerPath) {
			markerPath = filepath.Join(repo, markerPath)
		}
		writeTestFile(t, markerPath, "active")
		if !svc.repositoryOperationActive(context.Background(), repo) {
			t.Fatalf("missed %s", marker)
		}
		if err := os.Remove(markerPath); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCandidateCopyAndRenameKeepDiskAndIndexInSync(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	ctx := context.Background()
	for _, status := range []string{" C", " R"} {
		t.Run(strings.TrimSpace(status), func(t *testing.T) {
			tmp := t.TempDir()
			cand := &releaseCandidate{RepoRoot: root, Dir: tmp, Work: filepath.Join(tmp, "work"), Index: filepath.Join(tmp, "index")}
			writeTestFile(t, filepath.Join(cand.Work, "old.txt"), "same")
			writeTestFile(t, filepath.Join(root, "new.txt"), "same")
			if err := stageCandidateBlob(ctx, cand, "old.txt"); err != nil {
				t.Fatal(err)
			}
			change := parseChanges(status + " new.txt\x00old.txt\x00")[0]
			if err := applySelectedChange(ctx, cand, root, change); err != nil {
				t.Fatal(err)
			}
			staged, err := isolatedGit(ctx, cand, "ls-files", "-z")
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"new.txt", "old.txt"} {
				want := name == "new.txt" || status == " C"
				_, err := os.Stat(filepath.Join(cand.Work, name))
				if (err == nil) != want || strings.Contains(staged, name+"\x00") != want {
					t.Errorf("status %q, %s: want present=%t, stat=%v, index=%q", status, name, want, err, staged)
				}
			}
			got := classifyOne(root, change, nil)
			if strings.Contains(strings.Join(got.Reasons, " "), "复制") != (status == " C") {
				t.Errorf("wrong change description: %v", got.Reasons)
			}
		})
	}
}

func TestUnstableSourceIsNotMissing(t *testing.T) {
	root := t.TempDir()
	change := FileChange{Path: "data.txt", Status: " M", Tracked: true}
	path := filepath.Join(root, change.Path)
	writeTestFile(t, path, "data")
	err := readStableSource(context.Background(), path, func(file *os.File, info os.FileInfo) error {
		writeTestFile(t, path, "data changed")
		return nil
	})
	if err == nil || os.IsNotExist(err) {
		t.Fatal("changed file accepted", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if hashes, err := fileHashesContext(context.Background(), root, []FileChange{change}, nil); err == nil {
		t.Fatal("directory passed as a missing file", hashes)
	}
}

func statusFingerprint(repo, head, raw string, changes []FileChange) string {
	return statusFingerprintWithHashes(head, raw, changes, fileHashes(repo, changes, nil))
}

func fileHashes(repo string, changes []FileChange, excluded map[string]bool) map[string]string {
	out, _ := fileHashesContext(context.Background(), repo, changes, excluded)
	return out
}

func classifyChanges(repo string, changes []FileChange, rules []releaseconfig.FileRule, decisions []ManualDecision) []FileClassification {
	return applyDecisions(classifyChangesWithHashes(repo, changes, rules, nil), decisions)
}

func TestCopyBudgetAndDigestUseOpenedFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "source")
	dest := filepath.Join(root, "copy")
	writeTestFile(t, path, "abcd")
	ctx := context.Background()
	err := readStableSource(ctx, path, func(in *os.File, info os.FileInfo) error {
		writeTestFile(t, path, "abcd-overflow")
		return copySource(ctx, in, info, dest, nil, nil)
	})
	if err == nil {
		t.Fatal("growth accepted")
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "abcd" {
		t.Fatalf("copied past budget %q %v", got, err)
	}
	digest, size, err := sourceDigest(ctx, dest, nil)
	want := sha256.Sum256([]byte("abcd"))
	if err != nil || digest != hex.EncodeToString(want[:]) || size != 4 {
		t.Fatalf("%q %d %v", digest, size, err)
	}
	if _, err := candidateFileDigest(ctx, root, "copy", nil, func(io.Reader) error { return nil }); err != io.ErrUnexpectedEOF {
		t.Fatalf("incomplete digest accepted: %v", err)
	}
}
