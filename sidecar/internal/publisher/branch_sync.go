package publisher

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Sync decisions are recomputed locally. Clients cannot supply replacement code.
type BranchSyncRequest struct {
	Branch  string `json:"branch"`
	Remote  string `json:"remote"`
	RunID   string `json:"runId,omitempty"`
	Confirm string `json:"confirm,omitempty"`
	Undo    string `json:"undo,omitempty"`
}

type BranchSyncView struct {
	Ahead       int         `json:"ahead"`
	Behind      int         `json:"behind"`
	LocalFiles  int         `json:"localFiles"`
	RemoteFiles []string    `json:"remoteFiles"`
	Conflicts   []SyncBlock `json:"conflicts"`
	Token       string      `json:"token,omitempty"`
	Backup      string      `json:"backup,omitempty"`
	Applied     bool        `json:"applied"`
	Undone      bool        `json:"undone,omitempty"`
}

type SyncBlock struct {
	Path       string   `json:"path"`
	Line       int      `json:"line"`
	Resolution string   `json:"resolution,omitempty"`
	Labels     []string `json:"labels,omitempty"`
}

func syncChanged() *Error {
	return &Error{Code: "status_changed", Message: "分支、远端或本地文件已变化，请重新检查后再确认。"}
}

func syncBlocked(message string) *Error {
	return &Error{Code: "sync_blocked", Message: message}
}

func (s *Service) SyncBranch(parent context.Context, appID string, req BranchSyncRequest) (*BranchSyncView, error) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	app, err := s.store.GetApp(appID)
	if err != nil || app == nil {
		return nil, &Error{Code: "app_not_found", Message: "项目不存在"}
	}
	root, err := s.git(ctx, app.Cwd, "rev-parse", "--show-toplevel")
	if err != nil || root == "" {
		return nil, syncBlocked("无法读取项目仓库。")
	}
	root = canonicalRepositoryPath(root)
	if !s.reserve(root) {
		return nil, &Error{Code: "release_in_progress", Message: "该仓库正在发布，请稍后再试"}
	}
	defer s.release(root)
	pf, err := s.preflight(ctx, appID, false, false, false)
	if err != nil {
		return nil, err
	}
	if gitPathKey(pf.RepoRoot) != gitPathKey(root) || pf.HeadSHA == "" || pf.Branch == "" || pf.Branch != req.Branch ||
		req.Remote != pf.RemoteName || strings.HasPrefix(req.Remote, "-") || !contains(pf.Remotes, req.Remote) {
		return nil, syncChanged()
	}
	if req.RunID != "" {
		run, err := s.store.GetReleaseRun(req.RunID)
		if err != nil || run == nil || run.AppID != appID || run.Status != "failed" || run.ErrorCode != "branch_behind" ||
			run.Branch != pf.Branch || run.RemoteName != req.Remote || gitPathKey(run.RepoRoot) != gitPathKey(root) {
			return nil, syncChanged()
		}
	}
	for _, issue := range pf.BlockingIssues {
		if issue.Code == "staged_changes" {
			return nil, syncBlocked("请先在发布页取消暂存。文件修改会保留。")
		}
		return nil, &Error{Code: issue.Code, Message: issue.Message}
	}
	if err := validateCandidateIndex(ctx, root); err != nil {
		return nil, err
	}
	if req.Undo != "" {
		if req.Confirm != "" || req.RunID != "" {
			return nil, syncChanged()
		}
		return s.undoSync(ctx, appID, pf, req.Undo)
	}
	network, stop := commandContext(ctx, remotePreflightTimeout)
	defer stop()
	destinations, issue := s.pushDestinations(network, root, req.Remote)
	if issue != nil || len(destinations) != 1 {
		return nil, syncBlocked("需要唯一的上传地址，请检查远程仓库设置。")
	}
	tip, problem := s.releaseBranchTip(network, root, destinations[0], "refs/heads/"+pf.Branch)
	if problem != nil {
		return nil, problem
	}
	if tip == "" {
		return nil, syncBlocked("上传目标中没有当前分支，请检查远端设置。")
	}
	counts, err := s.git(ctx, root, "rev-list", "--left-right", "--count", pf.HeadSHA+"..."+tip)
	view := &BranchSyncView{LocalFiles: len(pf.Changes), RemoteFiles: []string{}, Conflicts: []SyncBlock{}}
	if n, scanErr := fmt.Sscan(counts, &view.Ahead, &view.Behind); err != nil || scanErr != nil || n != 2 {
		return nil, syncBlocked("无法比较本地和远端提交。")
	}
	if view.Behind == 0 || view.Ahead != 0 {
		if req.Confirm != "" {
			return nil, syncChanged()
		}
		return view, nil
	}
	names, err := s.gitRaw(ctx, root, "diff", "--no-renames", "--name-only", "-z", pf.HeadSHA, tip, "--")
	if err != nil {
		return nil, syncBlocked("无法读取远端改动。")
	}
	if names != "" {
		view.RemoteFiles = strings.Split(strings.TrimSuffix(names, "\x00"), "\x00")
	}
	gitDir, err := resolveGitDir(ctx, root)
	if err != nil {
		return nil, err
	}
	temp, err := os.MkdirTemp(gitDir, "rundock-sync-")
	if err != nil {
		return nil, syncBlocked("不能创建同步临时目录，请检查写入权限。")
	}
	defer os.RemoveAll(temp)
	// Only the alternate index sees local edits. Untracked files never enter
	// Git objects. Check ignored files explicitly before updating the checkout.
	work := &releaseCandidate{RepoRoot: root, GitDir: gitDir, Work: root, Dir: temp, Index: filepath.Join(temp, "local")}
	if _, err = isolatedGit(ctx, work, "read-tree", pf.HeadSHA); err != nil {
		return nil, syncBlocked("无法读取当前版本。")
	}
	if _, err = isolatedGit(ctx, work, "add", "-u", "--", "."); err != nil {
		return nil, syncBlocked("无法为本地改动创建快照。")
	}
	local, err := isolatedGit(ctx, work, "write-tree")
	if err != nil {
		return nil, syncBlocked("无法为本地改动创建快照。")
	}
	merged, err := s.mergeSyncTree(ctx, work, pf.HeadSHA, local, tip, view)
	if err != nil {
		return nil, err
	}
	if merged == "" {
		if req.Confirm != "" {
			return nil, syncChanged()
		}
		return view, nil
	}
	binding := strings.Join([]string{appID, root, pf.Branch, req.Remote, destinations[0], pf.HeadSHA, tip, pf.StatusFingerprint, local, merged}, "\x00")
	view.Token = fmt.Sprintf("%x", sha256.Sum256([]byte(binding)))
	if req.Confirm != "" && req.Confirm != view.Token {
		return nil, syncChanged()
	}
	work.Index = filepath.Join(temp, "local")
	if err := s.guardIncomingFiles(ctx, root, local, merged); err != nil {
		return nil, err
	}
	if _, err = isolatedGit(ctx, work, "read-tree", "-n", "-u", "-m", local, merged); err != nil {
		return nil, syncBlocked("有文件会被覆盖或已变化。请先检查未跟踪文件，再重新比较。")
	}
	if req.Confirm == "" {
		return view, nil
	}
	// Re-read mutable state after network and merge work. A preview isn't a
	// permission to apply it to a different checkout, even with the same HEAD.
	current, err := s.preflight(ctx, appID, false, false, false)
	if err != nil || gitPathKey(current.RepoRoot) != gitPathKey(root) || current.Branch != pf.Branch || current.RemoteName != req.Remote ||
		current.StatusFingerprint != pf.StatusFingerprint || len(current.BlockingIssues) > 0 {
		return nil, syncChanged()
	}
	if err = s.applySyncTree(ctx, work, pf, local, merged, tip, view); err != nil {
		return nil, err
	}
	s.discardSupersededCandidates(appID, root)
	s.rememberSync(appID, pf, local, merged, tip, view.Backup)
	if source, e := s.git(ctx, root, "remote", "get-url", req.Remote); e == nil && source == destinations[0] {
		ref := "refs/remotes/" + req.Remote + "/" + pf.Branch
		if old, e := s.git(ctx, root, "rev-parse", "--verify", ref); e == nil && old != tip {
			if _, e = s.git(ctx, root, "merge-base", "--is-ancestor", old, tip); e == nil {
				_, _ = s.git(ctx, root, "update-ref", "--no-deref", ref, tip, old)
			}
		}
	}
	view.Applied = true
	view.Token = ""
	view.Conflicts = []SyncBlock{}
	return view, nil
}

// Git may allow a checkout to replace ignored files. Reject an incoming
// addition if the path already exists (even a broken link), or an ancestor
// is a file or link. Do not attempt file/directory swaps or submodule updates.
func (s *Service) guardIncomingFiles(ctx context.Context, repo, local, merged string) error {
	raw, err := s.gitRaw(ctx, repo, "diff", "--raw", "--no-renames", "-z", local, merged, "--")
	if err != nil {
		return unsupportedSync()
	}
	records := strings.Split(raw, "\x00")
	for i := 0; i+1 < len(records); i += 2 {
		fields, path := strings.Fields(records[i]), records[i+1]
		if len(fields) != 5 || !filepath.IsLocal(path) || strings.ContainsAny(path, "\\:") {
			return unsupportedSync()
		}
		for _, mode := range []string{strings.TrimPrefix(fields[0], ":"), fields[1]} {
			if mode != "000000" && mode != "100644" && mode != "100755" {
				return unsupportedSync()
			}
		}
		if fields[4] != "A" {
			continue
		}
		current := repo
		parts := strings.Split(path, "/")
		for j, part := range parts {
			current = filepath.Join(current, part)
			info, err := os.Lstat(current)
			if os.IsNotExist(err) {
				break
			}
			if err != nil || j == len(parts)-1 || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return syncBlocked("本地已有同名文件，请先移动或改名再同步：" + path)
			}
		}
	}
	return nil
}

// Hold the normal index lock while git read-tree checks and updates the
// working files via a separate index. The real index must match the remote
// commit, so all remaining local modifications stay unstaged.
func (s *Service) applySyncTree(ctx context.Context, work *releaseCandidate, pf *Preflight, local, merged, tip string, view *BranchSyncView) error {
	repo := work.RepoRoot
	index := filepath.Join(work.GitDir, "index")
	lock, err := os.OpenFile(index+".lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return syncBlocked("Git 暂存区正在使用，请稍后再试。")
	}
	defer func() { lock.Close(); os.Remove(index + ".lock") }()
	branch, err := s.git(ctx, repo, "symbolic-ref", "HEAD")
	if err != nil || branch != "refs/heads/"+pf.Branch || s.repositoryOperationActive(ctx, repo) {
		return syncChanged()
	}
	if _, err = s.git(ctx, repo, "diff", "--cached", "--quiet", "--ita-visible-in-index", pf.HeadSHA, "--"); err != nil {
		return syncChanged()
	}
	work.Index = filepath.Join(work.Dir, "remote")
	if _, err = isolatedGit(ctx, work, "read-tree", tip); err != nil {
		return syncBlocked("无法读取远端版本。")
	}
	raw, err := os.ReadFile(work.Index)
	if err != nil {
		return syncBlocked("无法读取远端版本。")
	}
	if _, err = lock.Write(raw); err != nil || lock.Sync() != nil || lock.Close() != nil {
		return syncBlocked("无法写入暂存区，请检查磁盘空间。")
	}
	// A private ref keeps the exact tracked tree reachable, without adding a
	// commit to the user's branch or exposing local edits to a normal push.
	view.Backup = "refs/rundock/sync/" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if _, err = s.git(ctx, repo, "update-ref", view.Backup, local, ""); err != nil {
		return syncBlocked("未能保存同步前快照，已停止。")
	}
	work.Index = filepath.Join(work.Dir, "local")
	if ctx.Err() != nil {
		return syncChanged()
	}
	if err := s.guardIncomingFiles(ctx, repo, local, merged); err != nil {
		return err
	}
	// Once writing starts, a closed browser must not cancel the transaction.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if _, err = isolatedGit(writeCtx, work, "read-tree", "-u", "-m", local, merged); err != nil {
		return syncBlocked("写入文件失败，请核对本地文件。同步前快照：" + view.Backup)
	}
	rollback := func() error {
		if _, err := isolatedGit(writeCtx, work, "read-tree", "-u", "-m", merged, local); err != nil {
			return syncBlocked("文件恢复未完成，请检查仓库。同步前快照：" + view.Backup)
		}
		return syncChanged()
	}
	if _, err = s.git(writeCtx, repo, "update-ref", "-m", "RunDock: sync "+pf.RemoteName, branch, tip, pf.HeadSHA); err != nil {
		return rollback()
	}
	if err = os.Rename(index+".lock", index); err != nil {
		if _, err = s.git(writeCtx, repo, "update-ref", branch, pf.HeadSHA, tip); err != nil {
			return syncBlocked("分支已变化，请检查暂存区。同步前快照：" + view.Backup)
		}
		return rollback()
	}
	return nil
}
