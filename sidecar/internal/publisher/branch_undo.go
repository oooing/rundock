package publisher

import (
	"context"
	"os"
	"path/filepath"
)

// One undo per repository, scoped to this running service. The private Git
// snapshot remains available after restarts, but clients cannot select refs.
type syncUndo struct {
	app, branch, remote, head, local, merged, tip, backup string
}

func (s *Service) rememberSync(appID string, pf *Preflight, local, merged, tip, backup string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastSync == nil {
		s.lastSync = make(map[string]syncUndo)
	}
	s.lastSync[gitPathKey(pf.RepoRoot)] = syncUndo{appID, pf.Branch, pf.RemoteName, pf.HeadSHA, local, merged, tip, backup}
}

func (s *Service) undoSync(ctx context.Context, appID string, pf *Preflight, backup string) (*BranchSyncView, error) {
	root := pf.RepoRoot
	key := gitPathKey(root)
	s.mu.Lock()
	record, ok := s.lastSync[key]
	s.mu.Unlock()
	if !ok || record.app != appID || record.backup != backup || record.branch != pf.Branch || record.remote != pf.RemoteName || record.tip != pf.HeadSHA {
		return nil, syncChanged()
	}
	dir, err := resolveGitDir(ctx, root)
	if err != nil {
		return nil, err
	}
	temp, err := os.MkdirTemp(dir, "rundock-undo-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	work := &releaseCandidate{RepoRoot: root, GitDir: dir, Work: root, Dir: temp, Index: filepath.Join(temp, "local")}
	if _, err = isolatedGit(ctx, work, "read-tree", record.merged); err != nil {
		return nil, syncChanged()
	}
	// Check the complete post-sync tree, including edits that were never
	// committed. Files newly created since sync stay outside this index.
	if _, err = isolatedGit(ctx, work, "add", "-u", "--", "."); err != nil {
		return nil, syncChanged()
	}
	current, err := isolatedGit(ctx, work, "write-tree")
	if err != nil || current != record.merged {
		return nil, syncBlocked("同步后又有修改，已停止撤销，避免覆盖新内容。")
	}
	view := &BranchSyncView{Undone: true}
	if err := s.applySyncTree(ctx, work, pf, current, record.local, record.head, view); err != nil {
		return nil, err
	}
	s.mu.Lock()
	delete(s.lastSync, key)
	s.mu.Unlock()
	s.discardSupersededCandidates(appID, root)
	return view, nil
}
