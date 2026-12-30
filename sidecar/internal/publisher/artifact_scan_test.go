package publisher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
)

func TestArtifactPatternHandlesUnicodeNames(t *testing.T) {
	for _, pair := range [][2]string{{"产物/应用-*.zip", "产物/应用-1.0.0.zip"}, {"dist/版本?.zip", "dist/版本甲.zip"}, {"build/客户端/**", "build/客户端/a/b.exe"}} {
		if !globPattern(pair[0]).MatchString(pair[1]) {
			t.Errorf("did not match %q to %q", pair[0], pair[1])
		}
	}
}

func TestSingleStarDoesNotCrossDirectories(t *testing.T) {
	if globPattern("dist/*.zip").MatchString("dist/extra/test.zip") {
		t.Fatal("single star unexpectedly crosses directories")
	}
}

func TestArtifactScanFailureLeavesNoPartialRows(t *testing.T) {
	svc, repo, cleanup := newReleaseFixture(t)
	defer cleanup()
	run := &store.ReleaseRun{ID: "artifact-transaction", AppID: "app1", RepoRoot: repo, Status: "running", Stage: "target_build"}
	if err := svc.store.CreateReleaseRun(run); err != nil {
		t.Fatal(err)
	}
	target := planTarget{ID: "web", Name: "web", Artifacts: []string{"out/**", "extra/**"}}
	writePublisherFixture(t, repo, "out/one.txt", "abc")
	if err := os.WriteFile(filepath.Join(repo, "extra"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.captureTargetArtifacts(context.Background(), run, target, repo); err == nil {
		t.Fatal("invalid second artifact root accepted")
	}
	files, err := svc.store.ReleaseArtifacts(run.ID)
	if err != nil || len(files) != 0 {
		t.Fatalf("partial capture after error: %d files %v", len(files), err)
	}
}

func BenchmarkArtifactPatterns(b *testing.B) {
	files := make(worktreeSnapshot)
	for i := 0; i < 500; i++ {
		files["dist/"+string(rune(0x4e00+i))+".bin"] = worktreeEntry{Status: "??"}
	}
	patterns := []string{"out/*", "dist/*.txt", "dist/**"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if ok, _ := verifyBuildSideEffects(nil, files, patterns); !ok {
			b.Fatal("unexpected")
		}
	}
}
func TestArtifactPlanUsesTargetVersionAndStableOrder(t *testing.T) {
	run := &store.ReleaseRun{ID: "build", TargetVersion: "1.0.0", TagName: "v1.0.0", CommitSHA: "1234abcd"}
	plan := executionPlan{ReleaseVersions: []store.ReleaseVersion{{VersionGroupID: "mobile", TargetVersion: "3.2.1", TagName: "android/v3.2.1"}}}
	target := planTarget{ID: "android", VersionGroup: "mobile", WorkingDir: "应用", ArtifactRules: []releaseconfig.ArtifactRule{
		{Pattern: "发布/*-${VERSION}.zip", Min: 2, Max: 2},
		{Pattern: "发布/${TARGET_ID}-${COMMIT_SHA}-*.zip", Min: 1, Max: 1},
	}}
	rows := []*store.ReleaseArtifact{}
	for _, path := range []string{"应用/发布/客户端-3.2.1.zip", "应用/发布/android-1234abcd-3.2.1.zip", "应用/中间结果.bin"} {
		rows = append(rows, &store.ReleaseArtifact{ReleaseRunID: "build", TargetID: "android", Path: path, SizeBytes: 1, SHA256: strings.Repeat("f", 64)})
	}
	frozen := plan.targetRun(run, target)
	manifest, paths, err := localArtifactPlan(&frozen, target, rows)
	if err != nil || len(paths) != 2 || len(manifest.Files) != 2 || manifest.Files[0].Name != "发布/android-1234abcd-3.2.1.zip" || manifest.Files[1].Name != "发布/客户端-3.2.1.zip" {
		t.Fatalf("unexpected selection: %v %+v %v", paths, manifest, err)
	}
	other := plan.targetRun(run, planTarget{ID: "pc"})
	if other.TargetVersion != run.TargetVersion || other.TagName != "v1.0.0" {
		t.Fatal("inherited a sibling version")
	}
	rows[0].Path = "应用/发布/客户端-1.0.0.zip"
	if _, _, err = localArtifactPlan(&frozen, target, rows); err == nil {
		t.Fatal("missing package accepted")
	}
	rows[0].Path = "应用/../发布/客户端-3.2.1.zip"
	if _, _, err = localArtifactPlan(&frozen, target, rows); err == nil {
		t.Fatal("invalid metadata accepted")
	}
}
