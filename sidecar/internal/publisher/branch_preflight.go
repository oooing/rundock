package publisher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os/exec"
	"strings"

	"github.com/launcher-sidecar/internal/store"
)

// Freeze a comparison key, never raw push URLs (they can contain credentials).
func pushDestinationsHash(urls []string) string {
	hash := sha256.Sum256([]byte(redact(strings.Join(urls, "\n"))))
	return hex.EncodeToString(hash[:])
}

func (s *Service) pushDestinations(ctx context.Context, repo, remote string) ([]string, *Error) {
	if remote == "" || strings.HasPrefix(remote, "-") {
		return nil, &Error{Code: "remote_missing", Message: "没有可用的上传位置"}
	}
	urls, err := s.git(ctx, repo, "remote", "get-url", "--push", "--all", remote)
	if err != nil {
		issue := remoteFailure(ctx, "检查上传分支", urls, err)
		return nil, &Error{Code: issue.Code, Message: issue.Message}
	}
	destinations := nonEmptyLines(urls)
	for _, destination := range destinations {
		if strings.HasPrefix(destination, "-") {
			return nil, &Error{Code: "remote_check_failed", Message: "上传地址无效，已停止发布"}
		}
	}
	if len(destinations) == 0 {
		return nil, &Error{Code: "remote_check_failed", Message: "没有可用的上传地址，已停止发布"}
	}
	return destinations, nil
}

func (s *Service) frozenDestinations(ctx context.Context, run *store.ReleaseRun, plan *executionPlan) ([]string, *Error) {
	urls, issue := s.pushDestinations(ctx, run.RepoRoot, run.RemoteName)
	if issue != nil {
		return nil, issue
	}
	if plan != nil {
		if plan.PushDestinationsHash != "" {
			if pushDestinationsHash(urls) != plan.PushDestinationsHash {
				return nil, destinationChanged()
			}
		} else if plan.RemoteURL != "" && (len(urls) != 1 || redact(urls[0]) != plan.RemoteURL) {
			// Older records did not distinguish fetch and push addresses.
			return nil, destinationChanged()
		}
	}
	return urls, nil
}

func destinationChanged() *Error {
	return &Error{Code: "remote_destination_changed", Message: "远程仓库地址已改变，已停止上传。请重新发布以确认上传位置"}
}

func validObjectID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// Check the actual push destinations before changing versions or building.
// Object-only fetches leave the worktree, tracking refs and FETCH_HEAD intact.
func (s *Service) checkReleaseBranch(parent context.Context, run *store.ReleaseRun, plan *executionPlan, head string) *Error {
	ctx, cancel := commandContext(parent, remotePreflightTimeout)
	defer cancel()
	failure := func(output string, err error) *Error {
		issue := remoteFailure(ctx, "检查上传分支", output, err)
		return &Error{Code: issue.Code, Message: issue.Message}
	}
	destinations, issue := s.frozenDestinations(ctx, run, plan)
	if issue != nil {
		return issue
	}
	branchRef := "refs/heads/" + run.Branch
	for _, destination := range destinations {
		tip, problem := s.releaseBranchTip(ctx, run.RepoRoot, destination, branchRef)
		if problem != nil {
			return problem
		}
		if tip == "" {
			continue // Publishing a new branch is allowed.
		}
		out, err := s.git(ctx, run.RepoRoot, "merge-base", "--is-ancestor", tip, head)
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || ctx.Err() != nil {
				return failure(out, err)
			}
			return &Error{Code: "branch_behind", Message: "远端有尚未同步的代码，已在构建前停止。请先同步代码再发布。"}
		}
	}
	return nil
}

// Preview and publish must compare against the same push URL, even when the
// fetch URL or the locally cached tracking branch points somewhere else.
func (s *Service) releaseBranchTip(ctx context.Context, repo, destination, branchRef string) (string, *Error) {
	failure := func(output string, err error) (string, *Error) {
		issue := remoteFailure(ctx, "检查上传分支", output, err)
		return "", &Error{Code: issue.Code, Message: issue.Message}
	}
	raw, err := s.git(ctx, repo, "ls-remote", "--heads", destination, branchRef)
	if err != nil {
		return failure(raw, err)
	}
	if raw == "" {
		return "", nil
	}
	fields := strings.Fields(raw)
	if len(fields) != 2 || fields[1] != branchRef || !validObjectID(fields[0]) {
		return "", &Error{Code: "remote_check_failed", Message: "上传分支返回了无效的代码记录，已停止发布"}
	}
	tip := fields[0]
	return tip, s.ensureReleaseTip(ctx, repo, destination, branchRef, tip)
}

// Download missing objects without moving any local or tracking ref.
func (s *Service) ensureReleaseTip(ctx context.Context, repo, destination, branchRef, tip string) *Error {
	if _, err := s.git(ctx, repo, "cat-file", "-e", tip+"^{commit}"); err != nil {
		out, err := s.git(ctx, repo, "fetch", "--refmap=", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", destination, branchRef)
		if err != nil {
			issue := remoteFailure(ctx, "检查上传分支", out, err)
			return &Error{Code: issue.Code, Message: issue.Message}
		}
		if _, err := s.git(ctx, repo, "cat-file", "-e", tip+"^{commit}"); err != nil {
			return syncStale()
		}
	}
	return nil
}
