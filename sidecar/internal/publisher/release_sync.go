package publisher

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
)

// Created by the server for a single accepted tree. No branch tip, version
// floor or destination can be supplied by the client when starting a release.
type ReleaseSync struct {
	LocalHead    string             `json:"localHead"`
	RemoteHead   string             `json:"remoteHead"`
	Base         string             `json:"base,omitempty"`
	Destinations string             `json:"destinations"`
	Ahead        int                `json:"ahead"`
	Behind       int                `json:"behind"`
	Versions     []SyncVersion      `json:"versions"`
	Resolution   *ReleaseResolution `json:"resolution,omitempty"`
}

// A proposal is not approval. Only the checks bound to this candidate can
// promote it to an accepted preview. No client-supplied resolution is used.
type ReleaseResolution struct {
	RuleBlocks     int `json:"ruleBlocks,omitempty"`
	AIBlocks       int `json:"aiBlocks,omitempty"`
	requiredChecks []string
	Conflicts      []string       `json:"conflicts"`
	Pages          []RepairedPage `json:"pages"`
}

type RepairedPage struct {
	Path         string `json:"path"`
	DuplicateIDs int    `json:"duplicateIds"`
	UniqueIDs    int    `json:"uniqueIds"`
}

type SyncVersion struct {
	GroupID          string `json:"versionGroupId"`
	Prefix           string `json:"prefix"`
	LatestTag        string `json:"latestTag"`
	RemoteTag        string `json:"remoteTag"`
	RemoteTagCommit  string `json:"remoteTagCommit,omitempty"`
	RemoteVersion    string `json:"remoteVersion"`
	CommittedVersion string `json:"committedVersion,omitempty"`
	Suggested        string `json:"suggestedVersion"`
}

func syncStale() *Error {
	return &Error{Code: "release_sync_changed", Message: "分支或版本已更新，原预览已失效。请重新预览发布。"}
}

// Read the effective push destinations, including mirrors. A single tree
// cannot safely represent mirrors pointing to different branch tips.
func (s *Service) releaseRefs(parent context.Context, repo, remote, branch, frozen string) (string, string, map[string]string, error) {
	ctx, cancel := commandContext(parent, remotePreflightTimeout)
	defer cancel()
	destinations, issue := s.pushDestinations(ctx, repo, remote)
	if issue != nil {
		return "", "", nil, issue
	}
	key := pushDestinationsHash(destinations)
	if frozen != "" && frozen != key {
		return "", "", nil, destinationChanged()
	}
	var head string
	tags := make(map[string]string)
	branchRef := "refs/heads/" + branch
	for i, destination := range destinations {
		// Read the branch and tags from a single Git advertisement. Looking
		// them up separately can mix the two sides of a concurrent release.
		out, err := s.git(ctx, repo, "ls-remote", destination, branchRef, "refs/tags/*")
		if err != nil {
			failure := remoteFailure(ctx, "检查远端版本", out, err)
			return "", "", nil, &Error{Code: failure.Code, Message: failure.Message}
		}
		tip := ""
		for _, line := range nonEmptyLines(out) {
			fields := strings.Fields(line)
			if len(fields) != 2 || !validObjectID(fields[0]) || (fields[1] != branchRef && !strings.HasPrefix(fields[1], "refs/tags/")) {
				return "", "", nil, &Error{Code: "remote_check_failed", Message: "无法确认远端版本，请重新预览。"}
			}
			if fields[1] == branchRef {
				tip = fields[0]
			}
		}
		if i > 0 && tip != head {
			return "", "", nil, &Error{Code: "release_sync_mirrors", Message: "多个上传位置的分支内容不同，无法生成同一份发布预览。"}
		}
		head = tip
		if i == 0 && tip != "" && frozen == "" {
			if problem := s.ensureReleaseTip(ctx, repo, destination, branchRef, tip); problem != nil {
				return "", "", nil, problem
			}
		}
		for tag, revision := range parseTagRevisions(out) {
			if previous := tags[tag]; previous != "" && previous != revision {
				return "", "", nil, &Error{Code: "release_sync_mirrors", Message: "多个上传位置的同名版本指向不同提交，请先核对远端仓库。"}
			}
			tags[tag] = revision
		}
	}
	return head, key, tags, nil
}

func (s *Service) planReleaseSync(ctx context.Context, pf *Preflight, req *CandidateRequest, plan *executionPlan, groups []planVersionGroup) (*ReleaseSync, error) {
	if req.Intent != IntentFormal || req.PushRemote == nil || !*req.PushRemote || !shouldWriteVersions(*req) ||
		!contains(pf.Remotes, pf.RemoteName) || pf.Branch == "" || !validObjectID(pf.HeadSHA) {
		return nil, &Error{Code: "release_sync_invalid", Message: "发布预览需要有效的当前分支、远端和版本设置。"}
	}
	if len(pf.BlockingIssues) > 0 {
		issue := pf.BlockingIssues[0]
		return nil, &Error{Code: issue.Code, Message: issue.Message}
	}
	if err := plan.validateVersionScope(true); err != nil {
		return nil, err
	}
	if err := validateReleaseScope(pf, *req, plan); err != nil {
		return nil, err
	}
	head, key, tags, err := s.releaseRefs(ctx, pf.RepoRoot, pf.RemoteName, pf.Branch, "")
	if err != nil {
		return nil, err
	}
	snapshot := &ReleaseSync{LocalHead: pf.HeadSHA, RemoteHead: head, Destinations: key}
	tagNames := slices.Sorted(maps.Keys(tags))
	if head != "" && head != pf.HeadSHA {
		counts, err := s.git(ctx, pf.RepoRoot, "rev-list", "--left-right", "--count", pf.HeadSHA+"..."+head)
		if n, scanErr := fmt.Sscan(counts, &snapshot.Ahead, &snapshot.Behind); err != nil || scanErr != nil || n != 2 {
			return nil, &Error{Code: "release_sync_compare", Message: "无法比较本地和远端分支，已停止预览。"}
		}
		if snapshot.Ahead > 0 {
			if err := s.checkCommittedScope(ctx, pf, plan, head); err != nil {
				return nil, err
			}
		}
		if snapshot.Behind > 0 {
			base, err := s.git(ctx, pf.RepoRoot, "merge-base", "--all", pf.HeadSHA, head)
			if err != nil || !validObjectID(base) {
				return nil, &Error{Code: "release_sync_base", Message: "本地和远端没有唯一的共同起点，无法安全合并。请核对仓库和分支。"}
			}
			snapshot.Base = base
			// The target commands and rules must still describe this tree.
			if _, err := s.git(ctx, pf.RepoRoot, "diff", "--quiet", base, head, "--", releaseconfig.ManifestPath); err != nil {
				return nil, &Error{Code: "release_sync_config", Message: "远端修改了发布配置，请先核对并同步 .launcher/release.yaml 再预览。"}
			}
		}
	}
	root := pf.RepoRoot
	if head != "" {
		temp, err := newScratch("candidate")
		if err != nil {
			return nil, err
		}
		defer temp.cleanup()
		root = temp.Dir
	}
	for _, group := range groups {
		var v SyncVersion
		v.GroupID = group.ID
		localTag := pf.LatestTag
		if plan.NamespacedTags {
			v.Prefix = strings.TrimSpace(group.TagPrefix)
			if v.Prefix == "" {
				v.Prefix = group.ID
			}
			localTag = pf.LatestGroupTags[group.ID]
		}
		v.RemoteTag, _ = latestTagForPrefix(tagNames, v.Prefix)
		v.RemoteTagCommit = tags[v.RemoteTag]
		v.LatestTag, _ = latestTagForPrefix([]string{localTag, v.RemoteTag}, v.Prefix)
		refs, err := group.versionCandidates(pf.RepoRoot)
		if err != nil {
			return nil, &Error{Code: "version_file_invalid", Message: err.Error()}
		}
		if head != "" && len(group.VersionFiles) > 0 {
			v.RemoteVersion, err = versionAtRevision(ctx, pf.RepoRoot, head, snapshot.Base, filepath.Join(root, "remote"), group)
			if err != nil {
				return nil, err
			}
			// An unsaved edit can lower a version already in an outgoing commit.
			// The release must still advance past the committed version.
			if snapshot.Ahead > 0 {
				v.CommittedVersion, err = versionAtRevision(ctx, pf.RepoRoot, pf.HeadSHA, snapshot.Base, filepath.Join(root, "local"), group)
				if err != nil {
					return nil, err
				}
			}
			refs = v.appendReferences(refs)
		}
		if v.Prefix != "" {
			_, latest := latestTagForPrefix([]string{v.LatestTag}, v.Prefix)
			refs = append(refs, latest)
			v.Suggested = nextPatch(refs...)
		} else {
			v.Suggested = suggestReleaseVersion(refs, v.LatestTag)
		}
		target := plannedVersion(*req, pf, group.ID, len(groups))
		if req.VersionMode == "auto" {
			target = v.Suggested
			for i, item := range req.Versions {
				if item.VersionGroupID == group.ID || (len(req.SelectedTargets) == 0 && item.VersionGroupID == "repository") {
					req.Versions[i].TargetVersion = target
				}
			}
			if len(groups) == 1 || (len(req.Versions) > 0 && req.Versions[0].VersionGroupID == group.ID) {
				req.TargetVersion = target
			}
		}
		if v.Prefix != "" {
			err = validateNewVersion(target, refs)
		} else {
			err = validateReleaseVersion(target, refs, v.LatestTag)
		}
		if err != nil {
			return nil, &Error{Code: "release_sync_version", Message: "请核对 " + group.ID + " 的版本，建议使用 v" + v.Suggested + " 或更高版本。"}
		}
		snapshot.Versions = append(snapshot.Versions, v)
	}
	return snapshot, nil
}

func versionAtRevision(ctx context.Context, repo, revision, base, dest string, group planVersionGroup) (string, error) {
	available, err := copyVersionBlobs(ctx, repo, revision, base, dest, group)
	if err != nil {
		return "", err
	}
	values, err := available.versionCandidates(dest)
	if err != nil {
		return "", &Error{Code: "release_sync_version", Message: "无法读取已提交的版本文件，请先核对平台 " + group.ID + " 的版本配置。"}
	}
	var highest string
	var best semver
	for _, value := range values {
		number, valid := parseSemver(value)
		if !valid {
			return "", &Error{Code: "release_sync_version", Message: "已提交的版本格式不正确，请先核对平台 " + group.ID + " 的版本文件。"}
		}
		if highest == "" || compareSemver(number, best) > 0 {
			highest, best = value, number
		}
	}
	return highest, nil
}

func (v SyncVersion) appendReferences(versions []string) []string {
	if v.RemoteVersion != "" {
		versions = append(versions, v.RemoteVersion)
	}
	if v.CommittedVersion != "" {
		versions = append(versions, v.CommittedVersion)
	}
	return versions
}

func (snapshot *ReleaseSync) withReferenceVersions(groupID string, versions []string) []string {
	for _, v := range snapshot.Versions {
		if v.GroupID == groupID {
			return v.appendReferences(versions)
		}
	}
	return versions
}

func (snapshot *ReleaseSync) apply(pf *Preflight) error {
	for _, v := range snapshot.Versions {
		localTag := pf.LatestTag
		if v.Prefix != "" {
			localTag = pf.LatestGroupTags[v.GroupID]
		}
		if latest, _ := latestTagForPrefix([]string{localTag, v.RemoteTag}, v.Prefix); latest != v.LatestTag {
			return syncStale()
		}
		pf.SuggestedVersions[v.GroupID] = v.Suggested
		if v.Prefix != "" {
			pf.LatestGroupTags[v.GroupID] = v.LatestTag
		} else {
			pf.LatestTag = v.LatestTag
			pf.SuggestedVersion = v.Suggested
		}
	}
	return nil
}

func (s *Service) verifyReleaseSync(ctx context.Context, run *store.ReleaseRun, snapshot *ReleaseSync) error {
	head, _, tags, err := s.releaseRefs(ctx, run.RepoRoot, run.RemoteName, run.Branch, snapshot.Destinations)
	if err != nil {
		return err
	}
	if head != snapshot.RemoteHead {
		return syncStale()
	}
	tagNames := slices.Sorted(maps.Keys(tags))
	for _, v := range snapshot.Versions {
		if tag, _ := latestTagForPrefix(tagNames, v.Prefix); tag != v.RemoteTag || tags[tag] != v.RemoteTagCommit {
			return syncStale()
		}
	}
	return nil
}

// Only omit a new version source if Git confirms it has never existed in
// either input. A deletion, failed read or LFS pointer must stop the preview.
// The final candidate still has to contain every configured version source.
func copyVersionBlobs(ctx context.Context, repo, revision, base, dest string, group planVersionGroup) (planVersionGroup, error) {
	available := planVersionGroup{ID: group.ID}
	for _, file := range group.VersionFiles {
		rel, err := secureCandidateRel(file.Path)
		if err != nil {
			return available, err
		}
		raw, err := exec.CommandContext(ctx, "git", "-C", repo, "cat-file", "blob", revision+":"+rel).Output()
		if err != nil {
			missing := func(tree string) bool {
				entry, err := gitOutput(ctx, repo, "--literal-pathspecs", "ls-tree", "-z", tree, "--", rel)
				return err == nil && entry == ""
			}
			if missing(revision) && (base == "" || missing(base)) {
				continue
			}
		}
		if err != nil || isLFSPointer(raw) {
			return available, &Error{Code: "release_sync_version", Message: "无法读取基准或远端版本文件，请核对是否被删除：" + rel}
		}
		path := filepath.Join(dest, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return available, err
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			return available, err
		}
		available.VersionFiles = append(available.VersionFiles, file)
	}
	return available, nil
}
