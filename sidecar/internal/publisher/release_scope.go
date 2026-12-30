package publisher

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/launcher-sidecar/internal/releaseconfig"
)

// A commit is indivisible when pushed. Inspect all outgoing commits, including
// files changed and later reverted. Filtering worktree changes alone would
// still expose other platforms in branch history.
func (s *Service) checkCommittedScope(ctx context.Context, pf *Preflight, plan *executionPlan, remote string) error {
	if !plan.NamespacedTags || len(plan.VersionGroups) == len(pf.config.VersionGroups) {
		return nil
	}
	raw, err := s.gitRaw(ctx, pf.RepoRoot, "log", "--format=", "--diff-merges=first-parent", "--name-only", "--no-renames", "-z", remote+".."+pf.HeadSHA, "--")
	if err != nil {
		return &Error{Code: "release_sync_compare", Message: "无法核对本地未上传的提交，请重新预览。"}
	}
	files := []FileClassification{}
	seen := map[string]bool{}
	for _, name := range strings.Split(raw, "\x00") {
		if name != "" && !seen[name] {
			seen[name] = true
			files = append(files, FileClassification{Path: name})
		}
	}
	assignVersionGroups(files, pf.config)
	var outside []string
	for _, file := range files {
		if !inSelectedGroups(file, plan.VersionGroups) {
			outside = append(outside, file.Path)
		}
	}
	if len(outside) > 0 {
		return &Error{Code: "release_sync_commits", Message: fmt.Sprintf("未上传的提交中有 %d 个文件不属于所选平台，无法只上传其中一部分。请核对发布范围，或先单独保存并同步代码。\n%s", len(outside), strings.Join(outside, "\n"))}
	}
	return nil
}

func inSelectedGroups(file FileClassification, groups []planVersionGroup) bool {
	for _, group := range groups {
		if slices.Contains(file.VersionGroups, group.ID) {
			return true
		}
	}
	return false
}

// Compare before generating version bumps. A local checkout can be entirely
// clean while the remote has unreleased changes, or contain edits that were
// already merged into the latest release. Neither is decided by HEAD alone.
func (snapshot *ReleaseSync) checkReleaseContent(ctx context.Context, cand *releaseCandidate, cfg *releaseconfig.Config, selected bool) error {
	tree, err := isolatedGit(ctx, cand, "write-tree")
	if err != nil || !validObjectID(tree) {
		return syncStale()
	}
	if selected {
		remoteTree, err := isolatedGit(ctx, cand, "rev-parse", snapshot.RemoteHead+"^{tree}")
		if err != nil {
			return syncStale()
		}
		if tree != remoteTree {
			return nil
		}
	}
	for _, version := range snapshot.Versions {
		if version.LatestTag == "" {
			return nil // First release for this group.
		}
		base := version.RemoteTagCommit
		if version.LatestTag != version.RemoteTag {
			base = "refs/tags/" + version.LatestTag
		}
		raw, err := isolatedGit(ctx, cand, "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", base, tree, "--")
		if err != nil {
			return &Error{Code: "release_sync_compare", Message: "无法核对上次发布的内容，请先同步版本记录再预览。"}
		}
		if raw == "" {
			continue
		}
		if version.Prefix == "" || len(snapshot.Versions) == len(cfg.VersionGroups) {
			return nil
		}
		var changes []FileClassification
		for _, name := range strings.Split(raw, "\x00") {
			if name != "" {
				changes = append(changes, FileClassification{Path: name})
			}
		}
		assignVersionGroups(changes, cfg)
		for _, file := range changes {
			if slices.Contains(file.VersionGroups, version.GroupID) {
				return nil
			}
		}
	}
	return &Error{Code: "release_sync_unchanged", Message: "所选平台与上次发布内容相同，无需重复发布。"}
}

// These are selection hints, not a dependency graph. A shared repository
// root is not evidence that every demo, workflow and sibling app belongs to
// a single target. Keep unassigned files visible and explicitly selectable.
func assignVersionGroups(files []FileClassification, cfg *releaseconfig.Config) {
	if cfg == nil || len(cfg.VersionGroups) < 2 || len(files) == 0 {
		return
	}
	roots := map[string][]string{}
	exact := map[string][]string{}
	add := func(dir, group string) {
		dir = path.Clean(filepath.ToSlash(dir))
		if dir != "." && group != "" {
			roots[dir] = appendUniqueSource(roots[dir], group)
		}
	}
	for _, group := range cfg.VersionGroups {
		for _, file := range group.VersionFiles {
			name := filepath.ToSlash(file.Path)
			exact[name] = appendUniqueSource(exact[name], group.ID)
			add(path.Dir(name), group.ID)
		}
	}
	for _, target := range cfg.Targets {
		add(target.WorkingDir, target.VersionGroup)
	}
	for _, target := range cfg.Targets {
		dir := path.Clean(filepath.ToSlash(target.WorkingDir))
		switch strings.ToLower(target.Kind) {
		case "server", "backend", "service", "docker":
			// Use the same server directory conventions as target discovery
			// when the build runs at the common parent of several packages.
			sharedParent := dir == "."
			for child, owners := range roots {
				if strings.HasPrefix(child, dir+"/") && !slices.Contains(owners, target.VersionGroup) {
					sharedParent = true
					break
				}
			}
			if sharedParent {
				roots[dir] = slices.DeleteFunc(roots[dir], func(id string) bool { return id == target.VersionGroup })
				for _, sub := range []string{"backend", "server", "api"} {
					root := path.Join(dir, sub)
					if len(roots[root]) == 0 {
						add(root, target.VersionGroup)
					}
				}
			}
		}
	}
	owners := func(rel string) []string {
		if groups := exact[rel]; len(groups) > 0 {
			return groups
		}
		for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if groups := roots[dir]; len(groups) > 0 {
				return groups
			}
		}
		return nil
	}
	for i := range files {
		file := &files[i]
		file.VersionGroups = owners(file.Path)
		// Moving across groups needs an explicit choice; never remove the
		// source file as a side effect of selecting only its destination.
		if file.OldPath != "" && !slices.Equal(file.VersionGroups, owners(file.OldPath)) {
			file.VersionGroups = nil
		}
	}
}

// Unassigned and other-platform work stays out of the automatic selection.
// An explicitly checked item is permitted only for its reviewed content.
func validateReleaseScope(pf *Preflight, req CandidateRequest, plan *executionPlan) error {
	if !plan.NamespacedTags || len(plan.VersionGroups) == len(pf.config.VersionGroups) {
		return nil
	}
	chosen := selectedSet(req.SelectedPaths)
	manual := map[string]string{}
	for _, decision := range req.ManualDecisions {
		if decision.Decision == DecisionInclude {
			manual[decision.Path] = decision.ContentFingerprint
		}
	}
	for _, file := range pf.Classifications {
		if !chosen[file.Path] || (manual[file.Path] != "" && manual[file.Path] == file.ContentFingerprint) {
			continue
		}
		if !inSelectedGroups(file, plan.VersionGroups) {
			return &Error{Code: "release_scope_changed", Message: "文件不在本次平台的默认范围内，请重新确认后再预览：" + file.Path}
		}
	}
	return nil
}
