package publisher

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
)

// Two independent declarations conflict at exactly the same point. Use a
// private file remote so this test cannot create a real release.
func TestProjectMergeApprovalAndChecks(t *testing.T) {
	svc, repo, closeDB := newReleaseFixture(t)
	defer closeDB()
	ctx := context.Background()
	target := validExecutorTarget()
	target.Steps = releaseconfig.Steps{Check: "npm run typecheck", Build: "npm run build"}
	if _, err := svc.releaseConfig.Put(ctx, "app1", validExecutorConfig(target)); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(repo, "package.json"), `{"name":"demo","version":"1.0.0","scripts":{"typecheck":"tsc --noEmit","build":"vite build","test":"node --test tests/*.test.js"}}`)
	writeTestFile(t, filepath.Join(repo, "package-lock.json"), `{"name":"demo","version":"1.0.0","lockfileVersion":3,"packages":{"":{"version":"1.0.0"}}}`)
	const rel = "src/theme.ts"
	const base = "export const theme = 1\n"
	const local = "export const dim = 2\n"
	const incoming = "export const bright = 3\n"
	source := filepath.Join(repo, rel)
	writeTestFile(t, source, base)
	writeTestFile(t, filepath.Join(repo, "tests/theme.test.js"), "console.log('test')\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "web project")
	runGit(t, repo, "switch", "-c", "incoming")
	writeTestFile(t, source, base+incoming)
	runGit(t, repo, "commit", "-am", "independent incoming change")
	remote := strings.TrimSpace(runGit(t, repo, "remote", "get-url", "origin"))
	runGit(t, remote, "fetch", "--quiet", repo, "refs/heads/incoming:refs/heads/main")
	runGit(t, repo, "switch", "main")
	writeTestFile(t, source, base+local)
	head, upstream := runGit(t, repo, "rev-parse", "HEAD"), runGit(t, remote, "rev-parse", "refs/heads/main")
	index := runGit(t, repo, "ls-files", "-s")
	pf, err := svc.PreflightLocal(ctx, "app1")
	if err != nil {
		t.Fatal(err)
	}
	req := CandidateRequest{SmartSync: true, Intent: IntentFormal, StatusFingerprint: pf.StatusFingerprint, SelectedPaths: []string{rel},
		VersionMode: "auto", TargetVersion: "1.0.1", Versions: []ReleaseVersionInput{{VersionGroupID: "product", TargetVersion: "1.0.1"}},
		PushRemote: boolPtr(true), CreateTag: boolPtr(true), BuildMode: "local", SelectedTargets: []store.ReleaseTargetSelection{{TargetID: target.ID, Build: true}}}
	var ran []string
	svc.candidateCommand = func(_ context.Context, root string, p releaseconfig.CheckProfile) (string, string, string) {
		if root == repo {
			t.Fatal("check ran in working tree")
		}
		merged, ok := readMergeSource(root, rel)
		if !ok || merged != base+local+incoming {
			t.Fatalf("unexpected merge %q", merged)
		}
		if _, err := os.Stat(filepath.Join(root, "tracked.txt")); err != nil {
			t.Fatal("incomplete candidate", err)
		}
		ran = append(ran, p.Command)
		return CheckPassed, "# tests 2\n# pass 2\n# fail 0\n# cancelled 0\n# skipped 0\n# todo 0\n", ""
	}
	review := func(input CandidateRequest) *MergeReview {
		t.Helper()
		view, err := svc.PrepareCandidate(ctx, "app1", input)
		problem, ok := err.(*Error)
		if !ok || problem.MergeReview == nil || view != nil || len(ran) > 0 {
			t.Fatalf("expected review without executing anything: %v", err)
		}
		return problem.MergeReview
	}
	first := review(req)
	if len(first.Fingerprint) != 64 || first.AIBlocks != 0 || first.RuleBlocks != 1 || first.DownloadBytes != 0 || len(first.Commands) != 4 || !slices.Equal(first.Files, []string{rel}) {
		t.Fatalf("review %+v", first)
	}
	req.MergeApproval = first.Fingerprint
	changed := req
	changed.SkipChecks = true
	if view, err := svc.PrepareCandidate(ctx, "app1", changed); view != nil || err == nil {
		t.Fatal("checks bypassed")
	}
	changed = req
	// Automatic version suggestions ignore typed values. Switch to manual
	// to change the effective release plan that the user reviewed.
	changed.VersionMode = "manual"
	changed.Versions = []ReleaseVersionInput{{VersionGroupID: "product", TargetVersion: "1.0.2"}}
	changed.TargetVersion = "1.0.2"
	if other := review(changed); other.Fingerprint == first.Fingerprint {
		t.Fatal("approval reused across plans")
	}
	view, err := svc.PrepareCandidate(ctx, "app1", req)
	if err != nil {
		t.Fatal(err)
	}
	if view.Accepted || candidateReleaseReady(view, false) || len(ran) > 0 {
		t.Fatal("unverified candidate accepted")
	}
	view, err = svc.RunCandidateChecks(ctx, "app1", view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !candidateReleaseReady(view, false) || candidateReleaseReady(view, true) || !slices.Equal(first.Commands, ran) {
		t.Fatalf("summary %s accepted=%t checks=%+v commands=%v", view.Status, view.Accepted, view.CheckResults, ran)
	}
	res := view.Sync.Resolution
	if res.Pages == nil {
		t.Fatal("diagnostics require an empty list when no HTML pages were repaired")
	}
	if resolutionChecksPassed(res, view.CheckResults[:len(view.CheckResults)-1]) {
		t.Fatal("missing checks accepted")
	}
	for _, state := range []string{CheckFailed, CheckUnverified, CheckSkipped, CheckCancelled, CheckRunning} {
		bad := slices.Clone(view.CheckResults)
		bad[len(bad)-1].Status = state
		if resolutionChecksPassed(res, bad) {
			t.Errorf("accepted %s", state)
		}
	}
	if runGit(t, repo, "rev-parse", "HEAD") != head || runGit(t, remote, "rev-parse", "refs/heads/main") != upstream || runGit(t, repo, "ls-files", "-s") != index {
		t.Fatal("a real ref or the user's index changed")
	}
	if current, ok := readMergeSource(repo, rel); !ok || current != base+local {
		t.Fatal("working source changed")
	}
}

func TestProjectMergeIndependentValues(t *testing.T) {
	for _, tc := range []struct{ file, base, left, right, want string }{
		{"layout.ts", "const size = { w: 1, h: 2 };\n", "const size = { w: 3, h: 2 };\n", "const size = { w: 1, h: 4 };\n", "const size = { w: 3, h: 4 };\n"},
		{"layout.ts", "const size = { w: 1, h: 2 };\n", "const size = { w: 3, h: 2 };\n", "const size = { w: 4, h: 2 };\n", ""},
		{"layout.ts", "const size = { w: 1, h: 2 };\n", "const size = { width: 3, h: 2 };\n", "const size = { w: 1, h: 4 };\n", ""},
		{"x.js", "return {a: 1, a: 1}\n", "return {a: 1, a: 2}\n", "return {a: 3, a: 1}\n", ""},
		{"x.js", "return {a: 1, b: 1}\n", "return {a: 1, b: run()}\n", "return {a: 3, b: 1}\n", ""},
		{"module.go", "const A = 1\nconst B = 1\n", "const A = 2\nconst B = 1\n", "const A = 1\nconst B = 3\n", "const A = 2\nconst B = 3\n"},
		{"ui.py", "LEFT = 1\nTOP = 1\n", "LEFT = 2\nTOP = 1\n", "LEFT = 1\nTOP = 3\n", "LEFT = 2\nTOP = 3\n"},
		{"ui.py", "LEFT = 1\nTOP = 1\n", "LEFT = 2\n", "LEFT = 1\nTOP = 3\n", ""},
		{"ui.py", "LEFT = 1\n", "LEFT = 2\n", "LEFT = 3\n", ""},
		{"ui.ts", "const a = 1\n", "let a = 2\n", "const a = 1\n", ""},
		{"ui.ts", "", "const a = 1\nconst b = 2\n", "const c = 3\n", "const a = 1\nconst b = 2\nconst c = 3\n"},
		{"ui.ts", "", "const a = 1\nconst b = 2\n", "const a = 3\n", ""},
	} {
		item := &SyncBlock{Path: tc.file}
		got := mergeByRule(item, conflictText{base: tc.base, local: tc.left, remote: tc.right}, tc.left+tc.base+tc.right)
		if got != tc.want || (item.Resolution == "") != (tc.want == "") {
			t.Errorf("%s: got %q want %q", tc.file, got, tc.want)
		}
	}
}

func TestProjectMergeModelCannotSupplySource(t *testing.T) {
	block := conflictText{base: "if (kind === 'text') {\n", local: "if (kind === 'text' || kind === 'md') {\n", remote: "if (kind === 'text' || kind === 'html') {\n"}
	choice := proposeCombinedEdits("ui.ts", block)
	for _, id := range []string{"A", "B [end of text]"} {
		out, err := choice.selectOutput(id)
		if err != nil || strings.Count(out, "kind ===") != 3 || !strings.Contains(out, "'md'") || !strings.Contains(out, "'html'") {
			t.Fatalf("unexpected edit %q %v", out, err)
		}
	}
	for _, raw := range []string{"X", "A\nB", "A\nrun command", "B followed by code", "", block.local} {
		if text, err := choice.selectOutput(raw); text != "" || err == nil {
			t.Fatalf("accepted arbitrary model response %q", raw)
		}
	}
	choice.Second = ""
	if _, err := choice.selectOutput("B"); err == nil {
		t.Fatal("non-existent choice accepted")
	}
	for _, bad := range []conflictText{
		{base: "const age = 60", local: "const age = 20", remote: "const age = 40"},
		{base: block.base, local: block.local, remote: "if (kind === 'text' || user === 'html') {\n"},
		{base: block.base, local: block.local, remote: "if (kind === 'text' || send()) {\n"},
		{base: block.base, local: block.local, remote: block.local},
		{base: block.base, local: "", remote: block.remote},
	} {
		if opt := proposeCombinedEdits("lib.ts", bad); opt.First != "" {
			t.Errorf("unsafe proposal %q", opt.First)
		}
	}
}

func TestProjectMergeModelIntegrity(t *testing.T) {
	const original = "test bytes"
	asset := modelAsset{name: "model", size: int64(len(original)), digest: fmt.Sprintf("%x", sha256.Sum256([]byte(original)))}
	ctx := context.Background()
	if err := asset.verify(ctx, strings.NewReader(original), io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"fake bytes", original + "!", "test"} {
		if err := asset.verify(ctx, strings.NewReader(body), io.Discard); err == nil {
			t.Errorf("invalid asset %q", body)
		}
	}
	if err := asset.ensure(ctx, t.TempDir(), false); err == nil {
		t.Fatal("missing asset without download consent")
	}
}

func TestProjectMergeProtectsTestsAndOtherTargets(t *testing.T) {
	for _, file := range []string{"../lib/view.ts", "other/lib/view.ts", "web/scripts/build.mjs", "web/migrations/a.ts", "web/a.test.ts", "web/tests/lib.ts", "web/secret.ts", "web/.env", "web/package.json", "web/vite.config.ts", "web/auth/login.js"} {
		if mergeSourceAllowed(file, "web", nil) {
			t.Errorf("unsafe %s", file)
		}
	}
	if !mergeSourceAllowed("web/src/view.ts", "web", nil) || validMergedSource("a.html", `<div id="p"></div><span id="p"></span>`) {
		t.Fatal("scope or duplicate ID check")
	}
	include := mergeReviewFiles("web", []string{"web/style.css"}, []string{"web/home.html"})
	if !include("web/style.css") || !include("web/home.html") || !include("web/package.json") || !include("web/lib/util.ts") || include("web/data.bin") || include("other/src/app.ts") {
		t.Fatal("partial review scope")
	}
}

func TestProjectMergeMissingTestFiles(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	runGit(t, dir, "init", "-q", repo)
	writeTestFile(t, filepath.Join(repo, "web", "lib", "palette.spec.ts"), "import 'node:test'\n")
	writeTestFile(t, filepath.Join(repo, "web", "src", "palette.ts"), "export const shade = 1\n")
	runGit(t, repo, "add", ".")
	before := strings.TrimSpace(runGit(t, repo, "write-tree"))
	runGit(t, repo, "update-index", "--force-remove", "--", "web/lib/palette.spec.ts")
	after := strings.TrimSpace(runGit(t, repo, "write-tree"))
	cand := &releaseCandidate{RepoRoot: repo, Work: repo, Dir: dir, Index: filepath.Join(dir, "private-index")}
	ctx := context.Background()
	if err := verifyMergeTestFiles(ctx, cand, "web", after, after, before); err == nil || !strings.Contains(err.Error(), "palette.spec.ts") {
		t.Fatalf("missing test was not reported: %v", err)
	}
	if err := verifyMergeTestFiles(ctx, cand, "api", after, before); err != nil {
		t.Fatal("unrelated platform was blocked", err)
	}
	if err := verifyMergeTestFiles(ctx, cand, "web", before, after); err != nil {
		t.Fatal("adding a test was blocked", err)
	}
}

func TestProjectMergeTrustedCommands(t *testing.T) {
	scripts := map[string]string{"typecheck": "tsc --noEmit", "check": "npm publish", "lint": "eslint .", "postlint": "npm publish"}
	for _, tc := range []struct {
		kind, dir, command string
		allowed            bool
	}{
		{"node", ".", "npm run typecheck", true},
		{"node", "other", "npm run typecheck", false},
		{"node", ".", "npm run check", false},
		{"node", ".", "npm run lint", false},
		{"node", ".", "npm run typecheck && git push", false},
		{"node", ".", "npm publish", false},
		{"go", ".", "go vet ./...", true},
		{"go", ".", "go test ./... && git push", false},
		{"python", ".", "python -m unittest discover -s tests", true},
		{"python", ".", "python -m build", false},
	} {
		profile := releaseconfig.CheckProfile{Command: tc.command, WorkingDir: tc.dir}
		if got := supportedMergeCheck(&releaseCandidate{}, profile, ".", tc.kind, scripts); got != tc.allowed {
			t.Errorf("validation command %q in %s: allowed=%t", tc.command, tc.dir, got)
		}
	}
}

func TestProjectMergeCheckEnvironment(t *testing.T) {
	cand := &releaseCandidate{Dir: t.TempDir(), mergeValidation: &mergeValidation{python: []string{"TOOL_PYTHON=python"}}}
	for _, tc := range []struct {
		id, command string
		want        []string
	}{
		{projectBuild, "go build -mod=readonly ./...", []string{"GOCACHE=" + filepath.Join(cand.Dir, "go-cache"), "GOTOOLCHAIN=local"}},
		{projectTest + ":test", "node --test *.test.js", []string{"TOOL_PYTHON=python", "PYTHONDONTWRITEBYTECODE=1", "OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1"}},
		{projectBuild, "npm run build", nil},
	} {
		called := false
		runProjectValidation(context.Background(), cand, releaseconfig.CheckProfile{ID: tc.id, Command: tc.command},
			func(ctx context.Context, _ string, _ releaseconfig.CheckProfile) (string, string, string) {
				called = true
				got, _ := ctx.Value(mergeCheckEnvKey{}).([]string)
				if !slices.Equal(got, tc.want) {
					t.Errorf("%s got %v, want %v", tc.command, got, tc.want)
				}
				return CheckCancelled, "", ""
			})
		if !called {
			t.Fatalf("%s did not reach the check runner", tc.command)
		}
	}
}

func TestProjectMergeNodeCommands(t *testing.T) {
	for _, tc := range []struct{ script, want string }{
		{"tsx --test tests/*.test.ts", "node --import tsx --test --test-concurrency=1 tests/*.test.ts"},
		{"node --test spec/foo.spec.mjs tests/b.test.js", "node --test --test-concurrency=1 spec/foo.spec.mjs tests/b.test.js"},
		{"node --test ../other.test.js", ""}, {"node --test --test-only x.test.js", ""}, {"node --test tests/a.test.js && npm publish", ""},
		{"node --test tests/a.test.js&other", ""}, {"node --test /tmp/a.test.js", ""}, {"node --test x.js", ""},
	} {
		got, ok := isolatedNodeTests(map[string]string{"test": tc.script}, "test")
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%q -> %q", tc.script, got)
		}
	}
	if _, ok := isolatedNodeTests(map[string]string{"test": "node --test x.test.js", "posttest": "npm publish"}, "test"); ok {
		t.Fatal("hidden hook accepted")
	}
}
