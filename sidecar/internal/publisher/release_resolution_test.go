package publisher

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
)

func TestReleaseMergedPageIntegrity(t *testing.T) {
	// The two inputs contain the same sections in different orders. Git
	// can duplicate entire sections while reporting a clean merge.
	block := func(id string, n int) string {
		var page strings.Builder
		fmt.Fprintf(&page, `<section id="%s">`, id)
		for i := 1; i < n; i++ {
			fmt.Fprintf(&page, `<input id="%s-%d">`, id, i)
		}
		return page.String() + "</section>"
	}
	a, b, c := block("one", 7), block("two", 14), block("three", 28)
	doc := func(sections string) string { return "<main>" + sections + "</main>" }
	left, right, out := doc(a+b+c), doc(b+c+a), doc(b+a+c+a+b)
	ids, ok := inspectHTMLIDs(out, false)
	if !ok || duplicateIDCount(ids) != 21 || len(ids) != 49 || !onlyRepeatedSections(left, right, out) {
		t.Fatalf("expected 21 repeated IDs, 49 unique IDs and safe recovery: %v", ids)
	}
	if !uniqueHTMLIDs(left, false) || !uniqueHTMLIDs(right, false) || uniqueHTMLIDs(out, false) {
		t.Fatal("an input or the proposed merge was misclassified")
	}
	for _, tc := range []struct{ reason, left, right, out string }{
		{"lost content", left, right, doc(b + a + a + b)},
		{"changed remote field", left, strings.Replace(right, "<input", "<input required", 1), out},
		{"changed merged content", left, right, strings.Replace(out, "<input", "<input required", 1)},
		{"changed footer", left, right, out + "<script></script>"},
		{"not siblings", doc(a + "<aside>" + b + "</aside>" + c), right, out},
		{"already duplicated", out, right, out},
		{"nested sections", doc("<section>" + a + b + c + "</section>"), right, out},
		{"unclosed section", left, right, strings.TrimSuffix(out, "</section></main>")},
		{"nothing to remove", left, right, right},
	} {
		if onlyRepeatedSections(tc.left, tc.right, tc.out) {
			t.Errorf("incorrect repair: %s", tc.reason)
		}
	}
	mixed := `<input ID='x'><p id=&#120;></p><i id=x></i><!-- id='ignored' --><script>const s='<p id=x>'</script><input id='X'>`
	counted, ok := inspectHTMLIDs(mixed, false)
	if !ok || counted["x"] != 3 || counted["X"] != 1 || duplicateIDCount(counted) != 1 {
		t.Fatalf("bad markup count: %v", counted)
	}
}

func TestReleaseConflictStages(t *testing.T) {
	const name = "addon/a b.js"
	record := func(stage string) string {
		return "100644 " + strings.Repeat("a", 40) + " " + stage + "\t" + name + "\x00"
	}
	msg := "\x001\x00" + name + "\x00CONFLICT (contents)\x00diagnostic\x00"
	add := record("2") + record("3") + msg
	paths, _, ok := mergeContentPaths(add, true)
	if !ok || len(paths) != 1 || paths[0] != name {
		t.Fatal(paths)
	}
	if _, _, ok := mergeContentPaths(record("1")+add, false); !ok {
		t.Fatal("ordinary text conflict rejected")
	}
	if _, _, ok := mergeContentPaths(add, false); ok {
		t.Fatal("branch sync must not silently accept adds")
	}
	for _, bad := range []string{
		strings.Replace(add, " 2\t", " 23\t", 1),
		record("1") + record("3") + msg, add + "extra", strings.Replace(add, "100644", "100755", 1),
		strings.ReplaceAll(add, name, "../secret"), strings.Replace(add, "contents", "binary", 1),
		strings.Replace(add, "contents", "rename/delete", 1), add + msg[1:], strings.TrimSuffix(add, "\x00"),
	} {
		if _, _, ok := mergeContentPaths(bad, true); ok {
			t.Errorf("unsafe stages: %q", bad)
		}
	}
}

func TestReleaseForwardEdits(t *testing.T) {
	const imported = "import { plan, sync } from './api.js';\n"
	const enhanced = "import { plan, sync, check } from './api.js';\n"
	conflict := func(local, remote string) string {
		return "<<<<<<< left\n" + local + "||||||| base\n=======\n" + remote + ">>>>>>> right\n"
	}
	for _, tc := range []struct {
		name, local, remote, tail string
		want                      bool
	}{
		{"expanded import", enhanced, imported, "", true},
		{"lost identifier", enhanced, strings.Replace(imported, "sync", "deploy", 1), "", false},
		{"comment is not code", enhanced + "// deploy\n", strings.Replace(imported, "sync", "deploy", 1), "", false},
		{"remote change outside hunk", enhanced, imported, "start();\n", false},
		{"syntax error", enhanced + "foo(;\n", imported, "", false},
		{"different literal", "const a = allow('local', flag);\n", "const a = allow('remote');\n", "", false},
		{"lost timeout", "const a = delay(5, flag);\n", "const a = delay(10);\n", "", false},
		{"reversed permission", "if (admin) allow(user, flag);\n", "if (!admin) allow(user);\n", "", false},
		{"lost condition", "allow(user, admin, flag);\n", "if (admin) allow(user);\n", "", false},
		{"changed template", "const a = api(`/local`, flag);\n", "const a = api(`/remote`);\n", "", false},
		{"lost bool", "const a = delay(false, flag);\n", "const a = delay(true);\n", "", false},
		{"same content after deletion", "", "go();\n", "", false},
	} {
		if got := matchesForwardEdit("a.js", conflict(tc.local, tc.remote)+tc.tail, "left", "right", map[string]string{"a.js": tc.local}); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
	if !containsStyleLines("div{}\np{}\n", "div{}\n") || containsStyleLines("div{}\n", "div{}\ndiv{}\n") {
		t.Error("dropped styles")
	}
}

const passingNodeLog = "ℹ tests 3\nℹ pass 3\nℹ fail 0\nℹ cancelled 0\nℹ skipped 0\nℹ todo 0\n"

func TestReleaseMergeVerification(t *testing.T) {
	for _, valid := range []string{passingNodeLog, strings.ReplaceAll(strings.ReplaceAll(passingNodeLog, "ℹ", "#"), "\n", "\r\n")} {
		if n, ok := nodeTestCount(valid); !ok || n != 3 {
			t.Fatal("valid test run rejected")
		}
	}
	for _, bad := range []string{"", "npm test\n", passingNodeLog + passingNodeLog, strings.ReplaceAll(passingNodeLog, "3", "0"),
		strings.Replace(passingNodeLog, "pass 3", "pass 2", 1), strings.Replace(passingNodeLog, "fail 0", "fail 1", 1),
		strings.Replace(passingNodeLog, "skipped 0", "skipped 1", 1), strings.Replace(passingNodeLog, "todo 0", "todo 1", 1),
		strings.Replace(passingNodeLog, "cancelled 0", "cancelled 1", 1), strings.TrimSuffix(passingNodeLog, "ℹ todo 0\n"),
	} {
		if _, ok := nodeTestCount(bad); ok {
			t.Errorf("invalid summary accepted %q", bad)
		}
	}
	results := []CheckResult{}
	for _, id := range []string{mergePrevious, mergeCurrent, mergeBuild} {
		results = append(results, CheckResult{ID: id, Required: true, Status: CheckPassed})
	}
	view := &CandidateView{Status: CheckPassed, Accepted: true, CheckResults: results, Sync: &ReleaseSync{Resolution: &ReleaseResolution{
		Conflicts: []string{"a.js"}, Pages: []RepairedPage{{Path: "page.html", DuplicateIDs: 21}},
	}}}
	if !candidateReleaseReady(view, false) {
		t.Fatal("missing approved checks")
	}
	if mergeChecksPassed(append(results, results[0])) {
		t.Fatal("ambiguous duplicate verification results accepted")
	}
	clone := cloneView(*view)
	clone.Sync.Resolution.Conflicts[0] = "other.js"
	clone.Sync.Resolution.Pages[0].DuplicateIDs = 0
	if view.Sync.Resolution.Conflicts[0] != "a.js" || view.Sync.Resolution.Pages[0].DuplicateIDs != 21 {
		t.Fatal("shared resolution state")
	}
	for i := range results {
		for _, status := range []string{CheckSkipped, CheckFailed, CheckUnverified, CheckRunning, CheckCancelled, CheckPending} {
			results[i].Status = status
			if candidateReleaseReady(view, false) {
				t.Errorf("%s shouldn't permit confirmation", status)
			}
		}
		results[i].Status = CheckPassed
	}
	view.ChecksSkipped, view.Status = true, CheckSkipped
	if candidateReleaseReady(view, true) {
		t.Fatal("checks cannot be bypassed")
	}
}

func TestReleaseExtensionBuildOutput(t *testing.T) {
	root := t.TempDir()
	const manifest = `{"action":{"default_popup":"panel.html"},"background":{"service_worker":"worker.js"}}`
	const html = `<div id="main">Panel</div>`
	put := func(rel, body string) { writeTestFile(t, filepath.Join(root, "pkg", rel), body) }
	for _, dir := range []string{"", "dist/"} {
		put(dir+"manifest.json", manifest)
		put(dir+"panel.html", html)
	}
	if checkExtensionOutput(root, "pkg") == nil {
		t.Fatal("missing build output")
	}
	put("dist/worker.js", "console.log('ok')")
	if err := checkExtensionOutput(root, "pkg"); err != nil {
		t.Fatal(err)
	}
	put("dist/panel.html", html+html)
	if err := checkExtensionOutput(root, "pkg"); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("expected duplicate, got %v", err)
	}
	put("dist/panel.html", html+"extra")
	if checkExtensionOutput(root, "pkg") == nil {
		t.Fatal("different page")
	}
	put("dist/panel.html", html)
	put("dist/manifest.json", manifest+" ")
	if checkExtensionOutput(root, "pkg") == nil {
		t.Fatal("mismatched manifest")
	}
}

func TestReleaseExtensionFrozenTarget(t *testing.T) {
	local := validExecutorTarget()
	local.Kind, local.WorkingDir = "extension", "addon"
	local.Steps.Check, local.Steps.Build = "npm ci && npm test", "npm run build"
	cloud := local
	cloud.ID, cloud.Runner.Type, cloud.Steps = "online", "git-push", releaseconfig.Steps{Publish: "branch-push"}
	cfg := &releaseconfig.Config{Source: releaseconfig.SourceFile, Targets: []releaseconfig.Target{cloud, local}}
	req := CandidateRequest{SelectedTargets: []store.ReleaseTargetSelection{{TargetID: cloud.ID, Publish: true}}}
	check, ok := extensionCheckTarget(cfg, req)
	if !ok || check.ID != local.ID {
		t.Fatal("missing matching local verifier")
	}
	profiles, err := mergeCheckProfiles([]releaseconfig.CheckProfile{{ID: "target:" + local.ID}}, local)
	if err != nil || len(profiles) != 3 || profiles[0].Command != local.Steps.Check || profiles[2].Command != local.Steps.Build {
		t.Fatal("duplicate or unexpected commands")
	}
	if _, err := mergeCheckProfiles([]releaseconfig.CheckProfile{{ID: mergePrevious}}, local); err == nil {
		t.Fatal("overriding reserved ID")
	}
	for _, change := range []func(*releaseconfig.Target){
		func(target *releaseconfig.Target) { target.Enabled = false },
		func(target *releaseconfig.Target) { target.Steps.Build = "npm publish" },
		func(target *releaseconfig.Target) { target.Steps.Check = "npm ci && npm test && npm publish" },
		func(target *releaseconfig.Target) { target.WorkingDir = "other" },
		func(target *releaseconfig.Target) { target.VersionGroup = "other" },
	} {
		cfg.Targets[1] = local
		change(&cfg.Targets[1])
		if _, ok := extensionCheckTarget(cfg, req); ok {
			t.Error("unsafe verification configuration")
		}
	}
}

func TestReleaseExtensionPageWithoutMerge(t *testing.T) {
	ctx := context.Background()
	svc, repo, closeDB := newReleaseFixture(t)
	defer closeDB()
	const page = "addon/panel.html"
	target := releaseconfig.Target{Enabled: true, ID: "addon", Kind: "extension", WorkingDir: "addon"}
	pf := &Preflight{RepoRoot: repo, config: &releaseconfig.Config{Targets: []releaseconfig.Target{target}}}
	req := CandidateRequest{VersionMode: VersionModeUnchanged, SkipChecks: true,
		SelectedTargets: []store.ReleaseTargetSelection{{TargetID: target.ID}}}
	preview := func(file, status string) error {
		t.Helper()
		pf.Changes = []FileChange{{Path: file, Status: status}}
		req.SelectedPaths = []string{file}
		cand, err := svc.buildIsolatedCandidate(ctx, "app1", pf, req.SelectedPaths, req, nil, &ReleaseSync{})
		if cand != nil {
			cand.cleanup()
		}
		return err
	}
	const repeated = `<input id="user"><input id="user">`
	writeTestFile(t, filepath.Join(repo, page), repeated)
	requireSyncError(t, preview(page, "??"), "release_sync_html")
	const template = "web/template.html"
	writeTestFile(t, filepath.Join(repo, template), repeated)
	if err := preview(template, "??"); err != nil {
		t.Fatal("unrelated template", err)
	}
	runGit(t, repo, "add", page)
	runGit(t, repo, "commit", "-m", "page to remove")
	if err := os.Remove(filepath.Join(repo, page)); err != nil {
		t.Fatal(err)
	}
	if err := preview(page, " D"); err != nil {
		t.Fatal("deleted page", err)
	}
}

func TestReleaseExtensionConflictPreview(t *testing.T) {
	testExtensionPreview(t, false)
}

func TestReleaseExtensionPermissionChange(t *testing.T) {
	testExtensionPreview(t, true)
}

// A smaller version of the extension incident. With two independent
// insertions Git duplicates the controls without reporting an HTML conflict.
func testExtensionPreview(t *testing.T, changePermissions bool) {
	ctx := context.Background()
	svc, repo, closeDB := newReleaseFixture(t)
	defer closeDB()
	remote := strings.TrimSpace(runGit(t, repo, "remote", "get-url", "origin"))
	target := validExecutorTarget()
	target.Kind, target.WorkingDir = "extension", "addon"
	target.Steps.Check, target.Steps.Build = "npm ci && npm test", "npm run build"
	cfg := validExecutorConfig(target)
	cfg.VersionGroups[0].VersionFiles = []releaseconfig.VersionFile{
		{Path: "addon/manifest.json", Format: "json", JSONPointer: "/version"},
		{Path: "addon/package.json", Format: "json", JSONPointer: "/version"},
		{Path: "addon/package-lock.json", Format: "npm-lock"},
	}
	if _, err := svc.releaseConfig.Put(ctx, "app1", cfg); err != nil {
		t.Fatal(err)
	}
	put := func(path, body string) { writeTestFile(t, filepath.Join(repo, "addon", path), body) }
	metadata := func(version string) {
		put("manifest.json", `{"version":"`+version+`","action":{"default_popup":"panel.html"},"background":{"service_worker":"main.js"}}`)
		put("package.json", `{"version":"`+version+`","scripts":{"test":"node --test tests/*.test.mjs","build":"node scripts/build.mjs"}}`)
		put("package-lock.json", `{"version":"`+version+`","packages":{"":{"version":"`+version+`"}}}`)
	}
	const middle = "<section id='middle'>\n  Settings\n</section>\n"
	const extra = "<section id='tools'>Tools</section>\n"
	page := func(contents string) string { return "<main>\n" + contents + "</main>\n" }
	put("panel.html", page(middle))
	put("main.js", "const settings = read();\n")
	put("tests/base.test.mjs", "// original tests\n")
	metadata("1.0.0")
	commit := func() string {
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "fixture")
		return strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	}
	base := commit()
	runGit(t, repo, "switch", "-c", "incoming")
	shared := func() {
		put("tests/base.test.mjs", "// upstream tests\n")
		put("shared.js", "export const server = true;\n")
	}
	shared()
	metadata("1.0.1")
	if changePermissions {
		put("manifest.json", `{"version":"1.0.1","action":{"default_popup":"panel.html"},"background":{"service_worker":"main.js"},"permissions":["tabs"]}`)
	}
	put("panel.html", page(extra+middle))
	put("main.js", "const settings = read(server);\n")
	incoming := commit()
	runGit(t, remote, "fetch", "--quiet", repo, "refs/heads/incoming:refs/heads/main")
	runGit(t, remote, "update-ref", "refs/tags/v1.0.1", incoming)
	runGit(t, repo, "switch", "main")
	metadata("1.0.2")
	shared()
	put("panel.html", page(middle+extra))
	put("main.js", "const settings = read(server, options);\n")
	pf, err := svc.PreflightLocal(ctx, "app1")
	if err != nil {
		t.Fatal(err)
	}
	req := CandidateRequest{SmartSync: true, SkipChecks: true, Intent: IntentFormal, StatusFingerprint: pf.StatusFingerprint,
		VersionMode: "auto", TargetVersion: "1.0.3", Versions: []ReleaseVersionInput{{VersionGroupID: "product", TargetVersion: "1.0.3"}},
		PushRemote: boolPtr(true), CreateTag: boolPtr(true), BuildMode: "local",
		SelectedTargets: []store.ReleaseTargetSelection{{TargetID: target.ID, Build: true}},
	}
	for _, change := range pf.Changes {
		req.SelectedPaths = append(req.SelectedPaths, change.Path)
	}
	if changePermissions {
		req.SkipChecks = false
		_, err := svc.PrepareCandidate(ctx, "app1", req)
		requireSyncError(t, err, "release_sync_conflict")
		return
	}
	if _, err := svc.PrepareCandidate(ctx, "app1", req); err == nil {
		t.Fatal("unchecked conflict was accepted")
	} else {
		requireSyncError(t, err, "release_sync_checks_required")
	}
	req.SkipChecks = false
	view, err := svc.PrepareCandidate(ctx, "app1", req)
	if err != nil {
		t.Fatal(err)
	}
	if view.Accepted || view.Sync == nil || view.Sync.Resolution == nil {
		t.Fatalf("unexpected preview: %+v", view.Sync)
	}
	res := view.Sync.Resolution
	if len(res.Conflicts) != 1 || res.Conflicts[0] != "addon/main.js" || len(res.Pages) != 1 || res.Pages[0].DuplicateIDs != 1 {
		t.Fatalf("incorrect repairs: %+v", res)
	}
	if got := runGit(t, repo, "show", view.TreeHash+":addon/panel.html"); strings.TrimSpace(got) != strings.TrimSpace(page(middle+extra)) {
		t.Fatal("candidate did not contain the verified page", got)
	}
	var calls int
	svc.candidateCommand = func(_ context.Context, root string, p releaseconfig.CheckProfile) (string, string, string) {
		calls++
		if p.ID == mergeCurrent {
			return CheckFailed, "failed", "current test failed"
		}
		return CheckPassed, passingNodeLog, ""
	}
	result, err := svc.RunCandidateChecks(ctx, "app1", view.ID)
	if err != nil || calls != 2 || result.Accepted || result.Status != CheckFailed {
		t.Fatalf("failed run must stop before build: calls=%d err=%v result=%+v", calls, err, result)
	}
	if strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD")) != base || strings.TrimSpace(runGit(t, remote, "rev-parse", "main")) != incoming {
		t.Fatal("preview moved a branch")
	}
}

func TestReleasePreviousSuiteUsesSameApplication(t *testing.T) {
	_, repo, closeDB := newReleaseFixture(t)
	defer closeDB()
	put := func(rel, body string) { writeTestFile(t, filepath.Join(repo, "addon", rel), body) }
	commit := func() string {
		runGit(t, repo, "add", "addon")
		runGit(t, repo, "commit", "-m", "fixture")
		return strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	}
	put("tests/old.test.mjs", "old")
	put("main.js", "previous")
	previous := commit()
	if err := os.Remove(filepath.Join(repo, "addon/tests/old.test.mjs")); err != nil {
		t.Fatal(err)
	}
	put("tests/current.test.mjs", "current")
	put("main.js", "next")
	current := commit()
	cand := &releaseCandidate{RepoRoot: repo, GitDir: filepath.Join(repo, ".git"), TreeHash: current,
		View: CandidateView{Sync: &ReleaseSync{RemoteHead: previous, Resolution: &ReleaseResolution{Conflicts: []string{"addon/main.js"}}}}}
	profile := releaseconfig.CheckProfile{ID: mergePrevious, WorkingDir: "addon"}
	var temp string
	status, _, _ := runCandidateProfile(context.Background(), cand, profile, func(_ context.Context, root string, _ releaseconfig.CheckProfile) (string, string, string) {
		temp = root
		contents, ok := readMergeSource(root, "addon/main.js")
		test, oldOK := readMergeSource(root, "addon/tests/old.test.mjs")
		if root == repo || !ok || !oldOK || contents != "next" || test != "old" {
			t.Fatal("wrong application or tests")
		}
		if _, err := os.Stat(filepath.Join(root, "addon/tests/current.test.mjs")); !os.IsNotExist(err) {
			t.Fatal("test trees mixed")
		}
		return CheckPassed, passingNodeLog, ""
	})
	if status != CheckPassed || temp == "" {
		t.Fatal(status)
	}
	if _, err := os.Stat(temp); !os.IsNotExist(err) {
		t.Fatal("temporary verification directory retained")
	}
	status, _, _ = runCandidateProfile(context.Background(), cand, profile, func(_ context.Context, root string, _ releaseconfig.CheckProfile) (string, string, string) {
		writeTestFile(t, filepath.Join(root, "addon/main.js"), "rewritten during test")
		return CheckPassed, passingNodeLog, ""
	})
	if status != CheckUnverified {
		t.Fatal("a test changed its own application and still passed")
	}
	if gitStatus := runGit(t, repo, "status", "--porcelain"); gitStatus != "" {
		t.Fatal("real worktree modified", gitStatus)
	}
}
