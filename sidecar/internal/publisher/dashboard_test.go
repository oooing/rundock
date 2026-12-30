package publisher

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/launcher-sidecar/internal/store"
)

type cardRunner struct {
	execRunner
	status atomic.Int32
	other  atomic.Int32
}

func (r *cardRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	switch args[2] {
	case "--no-optional-locks":
		if args[3] == "status" {
			r.status.Add(1)
		}
	case "rev-parse", "tag", "remote":
	default:
		r.other.Add(1)
	}
	return r.execRunner.Run(ctx, dir, name, args...)
}

func TestDashboardMatchesPreflightWithoutRepeatedStatus(t *testing.T) {
	s, root, cleanup := newReleaseFixture(t)
	defer cleanup()
	ctx := context.Background()
	sub := filepath.Join(root, "sub-project")
	writeTestFile(t, filepath.Join(sub, "start.bat"), "@echo off")
	writeTestFile(t, filepath.Join(root, ".launcher", "diagnostics", "record.log"), "private")
	writeTestFile(t, filepath.Join(root, ".launcher", "release.yaml"), `{
		"schemaVersion":1,"versionGroups":[
			{"id":"web","name":"Web","currentVersion":"2.2.2","versionFiles":[]},
			{"id":"desktop","name":"Desktop","currentVersion":"3.1.2","versionFiles":[]}
		],"targets":[]
	}`)
	runGit(t, root, "remote", "set-url", "origin", "https://user:fixture@example.invalid/user/demo.git?token=demo")
	runGit(t, root, "remote", "add", "mirror", "git@other.invalid:owner/demo.git")
	runGit(t, root, "tag", "desktop/v7.8.9")
	runGit(t, root, "mv", "tracked.txt", "renamed.txt")
	a, err := s.store.GetApp("app1")
	if err != nil {
		t.Fatal(err)
	}
	add := func(id, dir string) {
		a.ID = id
		a.Name = id
		a.Cwd = dir
		a.EntryScript = filepath.Join(dir, "start.bat")
		if err := s.store.CreateApp(a); err != nil {
			t.Fatal(err)
		}
	}
	add("sub", sub)
	add("missing", filepath.Join(root, "missing"))
	add("plain", t.TempDir())
	profile := store.DefaultReleaseProfile("sub")
	profile.VersionStrategy = StrategyManual
	profile.RemoteName = "mirror"
	if err := s.store.UpsertReleaseProfile(profile); err != nil {
		t.Fatal(err)
	}
	baseline := map[string]*Preflight{}
	for _, id := range []string{"app1", "sub"} {
		pf, err := s.PreflightLocal(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		baseline[id] = pf
	}
	if len(baseline["sub"].CurrentVersions) != 2 {
		t.Fatalf("bad manifest fixture: %+v", baseline["sub"])
	}
	runner := &cardRunner{}
	s.runner = runner
	reload := func(ids ...string) map[string]CardGit {
		result := map[string]CardGit{}
		err := s.DashboardGit(ctx, ids, func(values map[string]CardGit) error {
			maps.Copy(result, values)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	values := reload("app1", "sub", "missing", "plain", "unknown", "app1")
	if len(values) != 2 || runner.status.Load() != 1 || runner.other.Load() != 0 {
		t.Fatalf("status calls %d unexpected %d cards %+v", runner.status.Load(), runner.other.Load(), values)
	}
	for id, pf := range baseline {
		card := values[id]
		if card.LatestTag != pf.LatestTag || len(pf.Changes) != card.DirtyCount || !maps.Equal(card.CurrentVersions, pf.CurrentVersions) {
			t.Fatalf("mismatch for %v: %+v vs %+v", id, card, pf)
		}
	}
	if values["app1"].RemoteURL != "https://example.invalid/user/demo.git" || values["sub"].RemoteURL != "other.invalid:owner/demo.git" {
		t.Fatalf("remote mixup: %+v", values)
	}
	other := filepath.Join(filepath.Dir(root), "linked")
	runGit(t, root, "worktree", "add", "--detach", other)
	add("linked", other)
	runGit(t, root, "tag", "v3.2.1")
	writeTestFile(t, filepath.Join(root, "other.txt"), "added")
	updated := reload("app1", "sub", "linked")
	if len(updated) != 3 || runner.status.Load() != 3 || updated["linked"].DirtyCount != 0 || updated["app1"].DirtyCount != values["app1"].DirtyCount+1 || updated["sub"].LatestTag != "v3.2.1" {
		t.Fatalf("worktree/refresh: %+v", updated)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.DashboardGit(ctx, []string{"app1"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestCardRemoteOmitsCredentialsAndLocalPaths(t *testing.T) {
	for _, raw := range []string{"https://user:fixture@example.invalid/u/repo.git?key=fixture#fixture", "ssh://git:fixture@example.invalid/org/proj.git", "fixture@host.invalid:org/repo.git"} {
		if got := cardRemote(raw); got == "" || strings.Contains(got, "fixture") {
			t.Fatalf("remote = %q", got)
		}
	}
	for _, raw := range []string{"file:///private/url/", "C:/projects/test.git", `C:\private\data`, "/tmp/project.git", "../sibling/project.git", ""} {
		if cardRemote(raw) != "" {
			t.Fatalf("unexpected web destination %q", raw)
		}
	}
}

type blockedCardRunner struct {
	execRunner
	waiting chan struct{}
	blocked string
}

func (r *blockedCardRunner) Run(ctx context.Context, dir, _ string, args ...string) (string, error) {
	if args[2] == "rev-parse" {
		if samePath(dir, r.blocked) {
			close(r.waiting)
			<-ctx.Done()
			return "", ctx.Err()
		}
		select {
		case <-r.waiting:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return dir, nil
	}
	return "", nil
}

func TestDashboardJoinsWorkersOnStreamFailure(t *testing.T) {
	s, root, cleanup := newReleaseFixture(t)
	defer cleanup()
	other := t.TempDir()
	writeTestFile(t, filepath.Join(other, ".git"), "fixture")
	app, err := s.store.GetApp("app1")
	if err != nil {
		t.Fatal(err)
	}
	app.ID, app.Cwd, app.Name = "other", other, "second"
	app.EntryScript = filepath.Join(other, "start.bat")
	if err := s.store.CreateApp(app); err != nil {
		t.Fatal(err)
	}
	s.runner = &blockedCardRunner{waiting: make(chan struct{}), blocked: root}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	closed := errors.New("closed")
	err = s.DashboardGit(ctx, []string{"other", "app1"}, func(map[string]CardGit) error { return closed })
	if !errors.Is(err, closed) || ctx.Err() != nil || len(s.cardSlots) != 0 {
		t.Fatalf("workers not drained: %v, %v, %d", err, ctx.Err(), len(s.cardSlots))
	}
}
