package publisher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBranchSync(t *testing.T) {
	for _, scenario := range []string{"clean", "untracked-collision", "ignored-collision", "dirty", "diverged", "stale", "staged", "conflict", "remote-changed"} {
		t.Run(scenario, func(t *testing.T) {
			svc, repo, cleanup := newReleaseFixture(t)
			defer cleanup()
			ctx := context.Background()
			req := BranchSyncRequest{Branch: "main", Remote: "origin"}
			remote := strings.TrimSpace(runGit(t, repo, "remote", "get-url", "origin"))
			path := filepath.Join(repo, "tracked.txt")
			if scenario == "conflict" {
				writeTestFile(t, path, "first\n2\n3\n4\n5\n6\nlast\n")
				runGit(t, repo, "add", "tracked.txt")
				runGit(t, repo, "commit", "-m", "base")
				runGit(t, repo, "push", "origin", "main")
				clone := filepath.Join(t.TempDir(), "writer")
				runGit(t, filepath.Dir(clone), "clone", "--branch", "main", remote, clone)
				writeTestFile(t, filepath.Join(clone, "tracked.txt"), "remote\n2\n3\n4\n5\n6\nremote end\n")
				runGit(t, clone, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-am", "remote")
				runGit(t, clone, "push", "origin", "main")
				writeTestFile(t, path, "local\n2\n3\n4\n5\n6\nlocal end\n")
			} else {
				advanceRemoteBranch(t, repo)
				if scenario == "untracked-collision" || scenario == "ignored-collision" {
					if scenario == "ignored-collision" {
						writeTestFile(t, filepath.Join(repo, ".git", "info", "exclude"), "README.md\n")
					}
					writeTestFile(t, filepath.Join(repo, "README.md"), "private\n")
				} else if scenario != "clean" {
					writeTestFile(t, path, "my work\n")
					writeTestFile(t, filepath.Join(repo, "new.txt"), "unsaved\n")
					if scenario == "diverged" {
						runGit(t, repo, "commit", "-am", "local")
					}
					if scenario == "staged" {
						runGit(t, repo, "add", "tracked.txt")
					}
				}
			}
			before := runGit(t, repo, "rev-parse", "HEAD")
			status := runGit(t, repo, "status", "--porcelain")
			view, err := svc.SyncBranch(ctx, "app1", req)
			if runGit(t, repo, "rev-parse", "HEAD") != before || runGit(t, repo, "status", "--porcelain") != status {
				t.Fatal("preview changed checkout")
			}
			if strings.HasSuffix(scenario, "collision") || scenario == "staged" {
				if err == nil {
					t.Fatalf("unsafe preview allowed: %+v", view)
				}
				return
			}
			if err != nil || view.Behind != 1 {
				t.Fatalf("preview: %+v %v", view, err)
			}
			if scenario == "diverged" {
				if view.Ahead != 1 || view.Token != "" {
					t.Fatalf("divergence: %+v", view)
				}
				return
			}
			if scenario == "conflict" {
				if len(view.Conflicts) != 2 || view.Token != "" || !unresolved(view.Conflicts) {
					t.Fatalf("unexpected automatic merge: %+v", view)
				}
				req.Confirm = "force"
				if _, err := svc.SyncBranch(ctx, "app1", req); err == nil || runGit(t, repo, "rev-parse", "HEAD") != before {
					t.Fatal("unsafe conflict applied")
				}
				return
			}
			if view.Token == "" {
				t.Fatal("no preview token")
			}
			req.Confirm = view.Token
			if scenario == "stale" {
				writeTestFile(t, path, "later edit\n")
			}
			if scenario == "remote-changed" {
				runGit(t, remote, "update-ref", "refs/heads/main", strings.TrimSpace(before))
			}
			result, err := svc.SyncBranch(ctx, "app1", req)
			if scenario == "stale" || scenario == "remote-changed" {
				if err == nil || runGit(t, repo, "rev-parse", "HEAD") != before {
					t.Fatal("stale confirmation applied")
				}
				return
			}
			if err != nil || !result.Applied || result.Backup == "" {
				t.Fatalf("apply: %+v %v", result, err)
			}
			if runGit(t, repo, "rev-parse", "HEAD") != runGit(t, remote, "rev-parse", "main") || runGit(t, repo, "diff", "--cached", "--name-only") != "" {
				t.Fatal("unexpected branch or index")
			}
			raw, _ := os.ReadFile(path)
			text := strings.ReplaceAll(string(raw), "\r\n", "\n")
			if scenario == "dirty" && (text != "my work\n" || !strings.Contains(runGit(t, repo, "status", "--porcelain"), "?? new.txt")) {
				t.Fatal("local edits lost")
			}
			if scenario == "clean" && runGit(t, repo, "status", "--porcelain") != "" {
				t.Fatal("dirty after clean sync")
			}
			req.Confirm, req.Undo = "", result.Backup
			if scenario == "dirty" {
				writeTestFile(t, path, "later edit\n")
				if _, err := svc.SyncBranch(ctx, "app1", req); err == nil {
					t.Fatal("undo overwrote a later edit")
				}
				writeTestFile(t, path, "my work\n")
			}
			undone, err := svc.SyncBranch(ctx, "app1", req)
			if err != nil || !undone.Undone || runGit(t, repo, "rev-parse", "HEAD") != before || runGit(t, repo, "status", "--porcelain") != status {
				t.Fatalf("undo failed: %v %+v", err, undone)
			}
		})
	}
}
