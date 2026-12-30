package publisher

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
)

func requireSyncError(t *testing.T, err error, code string) {
	t.Helper()
	issue, ok := err.(*Error)
	if !ok || issue.Code != code {
		t.Fatalf("want %s, got %+v", code, err)
	}
}

// Both the upload destination and the working copy live under t.TempDir.
// Only test the frozen commit locally. Never start the release worker.
func TestReleaseSyncIsolatedPlatformPreview(t *testing.T) {
	ctx := context.Background()
	svc, repo, closeDB := newReleaseFixture(t)
	defer closeDB()
	remote := strings.TrimSpace(runGit(t, repo, "remote", "get-url", "origin"))
	runGit(t, repo, "config", "core.autocrlf", "true")
	runGit(t, repo, "config", "merge.unused.driver", "false")
	web := validExecutorTarget()
	web.Kind, web.WorkingDir = "server", "code"
	extension := validExecutorTarget()
	extension.ID, extension.VersionGroup, extension.WorkingDir = "extension", "extension", "code/ext"
	const pkg = "code/web/package.json"
	const lock = "code/web/package-lock.json"
	const server = "code/backend/server.txt"
	const addon = "code/ext/main.js"
	const manifest = "code/ext/manifest.json"
	put := func(rel, body string) { writeTestFile(t, filepath.Join(repo, rel), body) }
	const base = "a\nb\nc\nd\ne\nf\ng\nh\n"
	const original = `{"version":"1.0.0","packages":{"":{"version":"1.0.0"}}}`
	put(pkg, `{"version":"1.0.0"}`)
	put(lock, original)
	put(server, base)
	put(addon, "initial\n")
	put(manifest, `{"version":"3.0.0"}`)
	cfg := &releaseconfig.Config{
		SchemaVersion: releaseconfig.SchemaVersion,
		VersionGroups: []releaseconfig.VersionGroup{
			{ID: "product", Name: "Web", TagPrefix: "web", VersionFiles: []releaseconfig.VersionFile{{Path: pkg, Format: "json", JSONPointer: "/version"}, {Path: lock, Format: "npm-lock"}}},
			{ID: "extension", Name: "Extension", VersionFiles: []releaseconfig.VersionFile{{Path: manifest, Format: "json", JSONPointer: "/version"}}},
		},
		Targets: []releaseconfig.Target{web, extension},
	}
	if _, err := svc.releaseConfig.Put(ctx, "app1", cfg); err != nil {
		t.Fatal(err)
	}
	commit := func(msg string) string {
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", msg)
		return strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	}
	baseline := commit("configure platforms")
	runGit(t, repo, "switch", "-c", "incoming")
	put(pkg, `{"version":"1.0.5","dependencies":{"player":"3.0.0"}}`)
	put(lock, `{"version":"1.0.5","packages":{"":{"version":"1.0.5"},"node_modules/player":{"version":"3.0.0"}}}`)
	put(server, strings.Replace(base, "a\n", "remote\n", 1))
	put(addon, "upstream edit\n")
	head := commit("remote feature and version")
	runGit(t, remote, "fetch", "--quiet", repo, "refs/heads/incoming:refs/heads/main")
	runGit(t, remote, "update-ref", "refs/tags/web/v1.0.7", head)
	runGit(t, remote, "update-ref", "refs/tags/extension/v8.9.9", head)
	runGit(t, repo, "switch", "main")
	put(pkg, `{"version":"0.6.0"}`)
	put(lock, strings.ReplaceAll(original, "1.0.0", "0.6.0"))
	put(server, strings.ReplaceAll(strings.Replace(base, "h\n", "local\n", 1), "\n", "\r\n"))
	put(addon, "local edit\n")
	put("code/other/demo.js", "leave on machine\n")
	pf, err := svc.PreflightLocal(ctx, "app1")
	if err != nil || !pf.CanRelease {
		t.Fatalf("preflight: %v %+v", err, pf.BlockingIssues)
	}
	req := CandidateRequest{
		SmartSync: true, SkipChecks: true, Intent: IntentFormal, StatusFingerprint: pf.StatusFingerprint,
		SelectedPaths: []string{server, pkg, lock}, VersionMode: "auto", TargetVersion: "1.0.1",
		Versions:   []ReleaseVersionInput{{VersionGroupID: "product", TargetVersion: "1.0.1"}},
		PushRemote: boolPtr(true), CreateTag: boolPtr(true), BuildMode: "local",
		SelectedTargets: []store.ReleaseTargetSelection{{TargetID: "web", Build: true}},
	}
	state := func() string {
		index, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		return string(index) + runGit(t, repo, "show-ref") + runGit(t, repo, "diff", "--binary") + runGit(t, remote, "show-ref")
	}
	before := state()
	view, err := svc.PrepareCandidate(ctx, "app1", req)
	if err != nil {
		t.Fatal(err)
	}
	if !view.Accepted || view.Sync == nil || view.Sync.Behind != 1 || view.Sync.Ahead != 0 ||
		view.Sync.RemoteHead != head || view.Sync.Base != baseline || len(view.Sync.Versions) != 1 {
		t.Fatalf("invalid preview %+v", view.Sync)
	}
	version := view.Sync.Versions[0]
	if version.Suggested != "1.0.8" || version.RemoteVersion != "1.0.5" || version.RemoteTag != "web/v1.0.7" || req.Versions[0].TargetVersion != "1.0.1" {
		t.Fatalf("version mismatch: %+v", version)
	}
	file := func(rel string) string { return runGit(t, repo, "show", view.TreeHash+":"+rel) }
	if !strings.Contains(file(pkg), `"version":"1.0.8"`) || !strings.Contains(file(pkg), `"player":"3.0.0"`) ||
		strings.Count(file(lock), "1.0.8") != 2 || !strings.Contains(file(lock), `"version":"3.0.0"`) ||
		file(server) != "remote\nb\nc\nd\ne\nf\ng\nlocal\n" || file(addon) != "upstream edit\n" ||
		runGit(t, repo, "ls-tree", view.TreeHash, "code/other/demo.js") != "" {
		t.Fatal("wrong merged tree")
	}
	if got := state(); got != before {
		t.Fatal("preview changed index, source or refs")
	}

	plan := &executionPlan{SchemaVersion: executionPlanSchemaVersion, CandidateID: view.ID, CandidateFingerprint: view.Fingerprint,
		CandidateTreeHash: view.TreeHash, Intent: IntentFormal, SkipChecks: true, Sync: view.Sync}
	raw, err := plan.marshal()
	if err != nil {
		t.Fatal(err)
	}
	run := &store.ReleaseRun{RepoRoot: repo, Branch: "main", AppID: "app1", RemoteName: "origin", ExecutionPlan: raw}
	run.CommitSHA, err = svc.commitAcceptedCandidate(ctx, run, plan, pf, "offline preview")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ensureFrozenCommit(ctx, run); err != nil {
		t.Fatal(err)
	}
	if state() != before {
		t.Fatal("isolated commit touched local branch or remote refs")
	}
	if err := svc.verifyReleaseSync(ctx, run, view.Sync); err != nil {
		t.Fatal(err)
	}
	runGit(t, remote, "update-ref", "refs/tags/web/v1.0.7", baseline, head)
	requireSyncError(t, svc.verifyReleaseSync(ctx, run, view.Sync), "release_sync_changed")
	runGit(t, remote, "update-ref", "refs/tags/web/v1.0.7", head, baseline)
	runGit(t, remote, "update-ref", "refs/heads/main", baseline, head)
	requireSyncError(t, svc.verifyReleaseSync(ctx, run, view.Sync), "release_sync_changed")
	queued, err := svc.Start(ctx, "app1", CreateRequest{
		SmartSync: true, SkipChecks: true, CandidateID: view.ID, Intent: req.Intent,
		StatusFingerprint: req.StatusFingerprint, VersionMode: req.VersionMode,
		SelectedPaths: req.SelectedPaths, SelectedTargets: req.SelectedTargets,
		PushRemote: req.PushRemote, CreateTag: req.CreateTag, BuildMode: req.BuildMode,
		TargetVersion: version.Suggested, ReleaseNotesConfirmed: true, ReleaseNotes: "Offline fixture",
		Versions: []ReleaseVersionInput{{VersionGroupID: "product", TargetVersion: version.Suggested}},
	})
	requireSyncError(t, err, "release_sync_changed")
	if queued != nil {
		t.Fatal("stale preview should not create a release")
	}
	runGit(t, remote, "update-ref", "refs/heads/main", head, baseline)
	pf.LatestGroupTags["product"] = "web/v1.1.0"
	requireSyncError(t, view.Sync.apply(pf), "release_sync_changed")

	manual := req
	manual.VersionMode = "manual"
	_, err = svc.PrepareCandidate(ctx, "app1", manual)
	requireSyncError(t, err, "release_sync_version")
	repeated := req
	repeated.SelectedPaths = []string{pkg, lock}
	_, err = svc.PrepareCandidate(ctx, "app1", repeated)
	requireSyncError(t, err, "release_sync_unchanged")
	repeated.SelectedPaths = nil
	_, err = svc.PrepareCandidate(ctx, "app1", repeated)
	requireSyncError(t, err, "release_sync_unchanged")
	runGit(t, remote, "update-ref", "refs/tags/web/v1.0.7", baseline, head)
	incoming, err := svc.PrepareCandidate(ctx, "app1", repeated)
	if err != nil || !incoming.Accepted || runGit(t, repo, "show", incoming.TreeHash+":"+server) != "remote\nb\nc\nd\ne\nf\ng\nh\n" {
		t.Fatalf("incoming Web updates should be previewable without local selections: %v", err)
	}
	runGit(t, remote, "update-ref", "refs/tags/web/v1.0.7", head, baseline)
	outside := req
	outside.SelectedPaths = []string{server, addon}
	_, err = svc.PrepareCandidate(ctx, "app1", outside)
	requireSyncError(t, err, "release_scope_changed")
	other := req
	other.SelectedTargets = []store.ReleaseTargetSelection{{TargetID: "extension", Build: true}}
	other.SelectedPaths = []string{addon}
	other.Versions = []ReleaseVersionInput{{VersionGroupID: "extension", TargetVersion: "3.0.1"}}
	_, err = svc.PrepareCandidate(ctx, "app1", other)
	requireSyncError(t, err, "release_sync_conflict")
	if !strings.Contains(err.Error(), addon) || strings.Contains(err.Error(), "local edit") || state() != before {
		t.Fatal("conflict did not preserve both sides or exposed source contents")
	}
	// A new version source on an outgoing Web commit has no upstream file yet.
	const extra = "code/web/new.json"
	put(extra, `{"version":"2.0.3"}`)
	put(pkg, `{"version":"1.0.9"}`)
	put(lock, strings.ReplaceAll(original, "1.0.0", "1.0.9"))
	runGit(t, repo, "add", extra, pkg, lock)
	runGit(t, repo, "commit", "-m", "local Web work")
	// Neither an unselected rollback nor the lower upstream tag should
	// erase the version recorded in our outgoing commit.
	put(pkg, `{"version":"0.4.1","private":true}`)
	put(lock, strings.ReplaceAll(original, "1.0.0", "0.4.1"))
	local := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	onlyWeb := &executionPlan{NamespacedTags: true, VersionGroups: []planVersionGroup{{ID: "product"}}}
	if err := svc.checkCommittedScope(ctx, &Preflight{RepoRoot: repo, HeadSHA: local, config: pf.config}, onlyWeb, head); err != nil {
		t.Fatal(err)
	}
	group := planVersionGroup(cfg.VersionGroups[0])
	group.VersionFiles = append(group.VersionFiles, releaseconfig.VersionFile{Path: extra, Format: "json", JSONPointer: "/version"})
	available, err := copyVersionBlobs(ctx, repo, head, baseline, t.TempDir(), group)
	if err != nil || len(available.VersionFiles) != 2 {
		t.Fatalf("missing first-release file should not mask existing versions: %v %+v", err, available)
	}
	_, err = copyVersionBlobs(ctx, repo, head, local, t.TempDir(), group)
	requireSyncError(t, err, "release_sync_version")
	fresh, err := svc.PreflightLocal(ctx, "app1")
	if err != nil {
		t.Fatal(err)
	}
	req.StatusFingerprint = fresh.StatusFingerprint
	req.SelectedPaths = []string{server}
	diverged, err := svc.PrepareCandidate(ctx, "app1", req)
	if err != nil || diverged.Sync.Ahead != 1 || diverged.Sync.Behind != 1 || diverged.Sync.Versions[0].CommittedVersion != "1.0.9" ||
		diverged.Sync.Versions[0].Suggested != "1.0.10" ||
		!strings.Contains(runGit(t, repo, "show", diverged.TreeHash+":"+extra), "2.0.3") ||
		runGit(t, repo, "show", diverged.TreeHash+":"+server) != "remote\nb\nc\nd\ne\nf\ng\nlocal\n" {
		t.Fatalf("independent changes not combined: %v", err)
	}
	mergedPackage := runGit(t, repo, "show", diverged.TreeHash+":"+pkg)
	if strings.Contains(mergedPackage, "private") || !strings.Contains(mergedPackage, `"player":"3.0.0"`) ||
		!strings.Contains(mergedPackage, `"version":"1.0.10"`) {
		t.Fatal("merging committed versions lost upstream data or included unselected edits")
	}
	plan.Sync = diverged.Sync
	plan.CandidateID = diverged.ID
	plan.CandidateTreeHash = diverged.TreeHash
	plan.CandidateFingerprint = diverged.Fingerprint
	run.ExecutionPlan, err = plan.marshal()
	if err != nil {
		t.Fatal(err)
	}
	before = state()
	run.CommitSHA, err = svc.commitAcceptedCandidate(ctx, run, plan, fresh, "offline divergence")
	if err != nil || svc.ensureFrozenCommit(ctx, run) != nil || state() != before ||
		strings.TrimSpace(runGit(t, repo, "show", "-s", "--format=%P", run.CommitSHA)) != head+" "+local {
		t.Fatalf("diverged commit must retain both histories without moving any ref: %v", err)
	}
	// An unpushed commit for another platform would ride along in history.
	runGit(t, repo, "add", addon)
	runGit(t, repo, "commit", "-m", "extension work")
	if err := svc.checkCommittedScope(ctx, &Preflight{RepoRoot: repo, HeadSHA: "HEAD", config: pf.config},
		onlyWeb, head); err == nil || !strings.Contains(err.Error(), addon) {
		t.Fatalf("allowed unrelated committed changes: %v", err)
	}
}

func TestReleaseSyncVersionWriterProtectsDependency(t *testing.T) {
	file := releaseconfig.VersionFile{Path: "package.json", Format: "json", JSONPointer: "/version"}
	raw := []byte(`{"dependencies":{"lib":{"version":"0.1.0"}},"version":"2.0.0"}`)
	wrong := bytes.Replace(raw, []byte("0.1.0"), []byte("2.0.1"), 1)
	requireSyncError(t, checkVersionEdit(file, raw, wrong, "2.0.1"), "release_sync_version")
	if err := checkVersionEdit(file, raw, bytes.Replace(raw, []byte("2.0.0"), []byte("2.0.1"), 1), "2.0.1"); err != nil {
		t.Fatal(err)
	}
}
