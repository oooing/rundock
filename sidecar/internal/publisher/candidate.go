package publisher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/projectpath"
	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
)

type releaseCandidate struct {
	mergeValidation     *mergeValidation
	modelCache          string
	scratch             *scratchWorkspace
	lastUsed            time.Time // guarded by candidatesMu
	FileModes           map[string]string
	ID                  string
	AppID               string
	RepoRoot            string
	GitDir              string
	Dir                 string
	Index               string
	Work                string
	Fingerprint         string
	Binding             string
	Request             CandidateRequest
	FileDigests         map[string]string
	SafetyReady         bool
	TreeHash            string
	HeadSHA             string
	Intent              string
	VersionFiles        map[string]bool
	FrozenRules         []releaseconfig.FileRule
	FrozenProfiles      []releaseconfig.CheckProfile
	AutomaticChecks     []CheckResult
	BaseClassifications []FileClassification
	TargetKinds         []string
	View                CandidateView
	cancel              context.CancelFunc
	mu                  sync.Mutex
}

func (s *Service) PrepareCandidate(ctx context.Context, appID string, req CandidateRequest) (*CandidateView, error) {
	pf, err := s.PreflightLocal(ctx, appID)
	if err != nil {
		return nil, err
	}
	if !s.reserve(pf.RepoRoot) {
		return nil, &Error{Code: "release_in_progress", Message: "该仓库已有发布或检查任务正在执行"}
	}
	defer s.release(pf.RepoRoot)
	if err := validateCandidateIndex(ctx, pf.RepoRoot); err != nil {
		return nil, err
	}
	if req.StatusFingerprint == "" || req.StatusFingerprint != pf.StatusFingerprint {
		return nil, &Error{Code: "status_changed", Message: "仓库内容已变化，请重新检查后再构建候选版本", Preflight: pf}
	}
	selected, err := validateSelected(req.SelectedPaths, pf.Changes)
	if err != nil {
		return nil, err
	}
	intent := strings.TrimSpace(req.Intent)
	if intent != IntentFormal && intent != IntentSaveProgress {
		return nil, &Error{Code: "invalid_intent", Message: "发布意图必须是保存进度或正式发布"}
	}
	req = normalizeCandidateRequest(req, pf)
	cfg := pf.config
	if cfg == nil {
		return nil, &Error{Code: "release_config_invalid", Message: "无法读取发布配置，请检查项目设置", Preflight: pf}
	}
	rules := append([]releaseconfig.FileRule{}, cfg.FileRules...)
	profiles := candidateCheckProfiles(req, pf, cfg)
	kinds := frozenTargetKinds(cfg, req.SelectedTargets)
	classifications := applyDecisions(pf.Classifications, req.ManualDecisions)
	chosen := selectedSet(selected)
	// This request already supersedes the previous selection. Release its tree
	// before materializing the replacement, instead of briefly doubling disk use.
	s.discardSupersededCandidates(appID, pf.RepoRoot)
	var plan *executionPlan
	if req.SmartSync || (shouldWriteVersions(req) && len(cfg.VersionGroups) > 0) {
		plan, err = s.planFromConfig(ctx, cfg, pf.RepoRoot, req.SelectedTargets)
		if err != nil {
			return nil, err
		}
	}
	groups := plan.candidateVersionGroups(pf)
	var syncPlan *ReleaseSync
	if req.SmartSync {
		syncPlan, err = s.planReleaseSync(ctx, pf, &req, plan, groups)
		if err != nil {
			return nil, err
		}
	}
	cand, err := s.buildIsolatedCandidate(ctx, appID, pf, selected, req, groups, syncPlan)
	if err != nil {
		return nil, err
	}
	kept := false
	defer func() {
		if !kept {
			cand.cleanup()
		}
	}()
	cand.Intent = intent
	// Consent is scoped to preparing this exact merge, never a release input.
	req.MergeApproval = ""
	cand.FrozenRules = rules
	if cand.mergeValidation != nil {
		profiles = cand.mergeValidation.profiles
	} else if syncPlan != nil && syncPlan.Resolution != nil && len(syncPlan.Resolution.Conflicts) != 0 {
		target, ok := extensionCheckTarget(cfg, req)
		if !ok || req.SkipChecks {
			return nil, syncStale()
		}
		profiles, err = mergeCheckProfiles(profiles, target)
		if err != nil {
			return nil, err
		}
	}
	cand.FrozenProfiles = profiles
	cand.TargetKinds = kinds
	cand.Request = req
	cand.Binding = candidateBinding(req, pf, cfg)
	scan, err := scanCandidate(ctx, cand, chosen, req.SkipChecks)
	if err != nil {
		return nil, err
	}
	cand.Fingerprint, err = candidateFingerprint(cand.HeadSHA, selected, req, cfg, cand.TreeHash, scan)
	if err != nil {
		return nil, err
	}
	if err = s.validateCandidateBinding(ctx, cand, req); err != nil {
		return nil, err
	}
	cand.View = CandidateView{ID: cand.ID, Fingerprint: cand.Fingerprint, Intent: intent, Classifications: classifications, SelectedPaths: selected, TreeHash: cand.TreeHash, Sync: syncPlan}
	if req.SkipChecks {
		// Skipping project checks never bypasses the snapshot or content binding.
		cand.View.Status = CheckSkipped
		if intent == IntentSaveProgress {
			cand.View.Status = "ready"
		}
		cand.View.SensitiveFindings = []SensitiveFinding{}
		cand.View.DependencyFindings = []DependencyFinding{}
		cand.View.CheckResults = []CheckResult{{ID: "rundock:pre-release", Name: "发布前检查", Status: CheckSkipped, Reason: "用户关闭了本次发布前检查"}}
		cand.View.Warnings = []string{"未检查敏感内容、文件依赖或项目测试"}
		cand.View.ChecksSkipped = true
		cand.View.Accepted = intent == IntentFormal
		cand.View.CanFormal = cand.View.Accepted
		cand.View.CanSaveProgress = true
	} else {
		cand.applyScan(scan, chosen)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	view := cloneView(cand.View)
	s.storeCandidate(cand)
	kept = true
	return view, nil
}

func (cand *releaseCandidate) applyScan(scan *candidateScan, chosen map[string]bool) {
	view := &cand.View
	cand.BaseClassifications = cloneView(CandidateView{Classifications: view.Classifications}).Classifications
	findings := scan.findings
	for _, path := range scan.paths {
		for _, rule := range cand.FrozenRules {
			if rule.Kind == releaseconfig.RuleSensitive && matchFileRule(rule.Pattern, path) {
				findings = append(findings, SensitiveFinding{Path: path, Kind: "sensitive-rule", Reason: "命中项目敏感规则", Redacted: "[blocked]"})
				break
			}
		}
	}
	findings = filterSensitiveExceptions(findings, cand.Request.SensitiveExceptions, scan.content)
	view.Warnings = []string{}
	view.SensitiveFindings = make([]SensitiveFinding, 0, len(findings))
	for _, finding := range findings {
		if finding.Kind == "credential-literal-review" {
			view.Warnings = append(view.Warnings, fmt.Sprintf("%s:%d · %s", finding.Path, finding.Line, finding.Reason))
		} else {
			view.SensitiveFindings = append(view.SensitiveFindings, finding)
		}
	}
	view.markSensitive(true)
	view.DependencyFindings = missingDependencies(cand.Work, cand.RepoRoot, view.SelectedPaths, view.Classifications, scan.imports)
	for _, item := range view.Classifications {
		if item.BaselineKept && !chosen[item.Path] {
			view.Warnings = append(view.Warnings, item.Path+" 的本次改动未选入，但基线提交中的内容仍在候选版本中")
		}
	}
	reviewOpen := unresolvedReview(view.Classifications, chosen, cand.Request.ManualDecisions)
	cand.AutomaticChecks = automaticCandidateChecks(view.SensitiveFindings, view.DependencyFindings, len(reviewOpen))
	view.CheckResults = append(append([]CheckResult{}, cand.AutomaticChecks...), plannedCheckResults(cand.FrozenProfiles, cand.TargetKinds)...)
	view.CanSaveProgress = len(view.SensitiveFindings) == 0
	cand.SafetyReady = view.CanSaveProgress && len(reviewOpen) == 0 && !hasBlockingDependency(view.DependencyFindings)
	view.CanFormal = cand.SafetyReady && applicableChecksReady(view.CheckResults)
	switch {
	case cand.Intent == IntentSaveProgress && view.CanSaveProgress:
		view.Status = "ready"
	case !cand.SafetyReady:
		view.Status = "blocked"
	case !view.CanFormal:
		view.Status = CheckUnverified
	default:
		view.Status = CheckPending
	}
}

func (view *CandidateView) markSensitive(explain bool) {
	if len(view.SensitiveFindings) == 0 {
		return
	}
	byPath := make(map[string]*FileClassification, len(view.Classifications))
	for i := range view.Classifications {
		item := &view.Classifications[i]
		byPath[item.Path] = item
	}
	for _, finding := range view.SensitiveFindings {
		if item := byPath[finding.Path]; item != nil {
			item.Category = CategorySensitive
			item.SelectedDefault = false
			item.SensitiveKind = finding.Kind
			if explain {
				item.Sources = appendUniqueSource(item.Sources, "scan")
				item.Reasons = append(item.Reasons, finding.Reason+"（已脱敏，不显示密钥原文）")
			}
		}
	}
}

func (s *Service) GetCandidate(appID, id string) (*CandidateView, error) {
	cand := s.lookupCandidate(id)
	if cand == nil || cand.AppID != appID {
		return nil, &Error{Code: "candidate_not_found", Message: "候选版本不存在或已失效"}
	}
	cand.mu.Lock()
	defer cand.mu.Unlock()
	return cloneView(cand.View), nil
}

func (s *Service) CancelCandidate(appID, id string) (*CandidateView, error) {
	cand := s.lookupCandidate(id)
	if cand == nil || cand.AppID != appID {
		return nil, &Error{Code: "candidate_not_found", Message: "候选版本不存在或已失效"}
	}
	cand.mu.Lock()
	if cand.cancel != nil {
		cand.cancel()
	}
	cand.View.Status = CheckCancelled
	cand.View.Accepted = false
	cand.View.CanFormal = false
	cand.View.CanSaveProgress = false
	for i := range cand.View.CheckResults {
		if cand.View.CheckResults[i].Status == CheckRunning || cand.View.CheckResults[i].Status == CheckPending {
			cand.View.CheckResults[i].Status = CheckCancelled
			cand.View.CheckResults[i].Reason = "已取消"
		}
	}
	view := cloneView(cand.View)
	cand.mu.Unlock()
	s.cleanIdleCandidates(time.Now())
	return view, nil
}

func (s *Service) buildIsolatedCandidate(ctx context.Context, appID string, pf *Preflight, selected []string, req CandidateRequest, groups []planVersionGroup, syncPlan *ReleaseSync) (*releaseCandidate, error) {
	workspace, err := newScratch("candidate")
	if err != nil {
		return nil, &Error{Code: "candidate_failed", Message: "无法创建隔离候选目录"}
	}
	dir := workspace.Dir
	keep := false
	defer func() {
		if !keep {
			_ = workspace.cleanup()
		}
	}()
	work := filepath.Join(dir, "tree")
	index := filepath.Join(dir, "index")
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, &Error{Code: "candidate_failed", Message: "无法创建隔离工作目录"}
	}
	gitDir, err := resolveGitDir(ctx, pf.RepoRoot)
	if err != nil {
		return nil, err
	}
	head, err := gitOutput(ctx, pf.RepoRoot, "rev-parse", "HEAD")
	if err != nil {
		return nil, &Error{Code: "candidate_failed", Message: "无法读取当前 HEAD"}
	}
	head = strings.TrimSpace(head)
	if pf.HeadSHA != "" && head != pf.HeadSHA {
		return nil, &Error{Code: "status_changed", Message: "HEAD 在预检后已变化，请重新检查"}
	}
	cand := &releaseCandidate{scratch: workspace, ID: newCandidateID(), AppID: appID, RepoRoot: pf.RepoRoot, GitDir: gitDir, Dir: dir, Index: index, Work: work, HeadSHA: head, VersionFiles: map[string]bool{}}
	if _, err := isolatedGit(ctx, cand, "read-tree", cand.HeadSHA); err != nil {
		return nil, &Error{Code: "candidate_failed", Message: "无法从当前 HEAD 读取隔离索引"}
	}
	if err := readCandidateTree(ctx, cand, cand.HeadSHA, syncPlan == nil || syncPlan.Behind == 0); err != nil {
		return nil, err
	}

	changeByPath := map[string]FileChange{}
	for _, change := range pf.Changes {
		changeByPath[filepath.ToSlash(change.Path)] = change
	}
	for _, path := range selected {
		change := changeByPath[path]
		if err := applySelectedChange(ctx, cand, pf.RepoRoot, change); err != nil {
			return nil, err
		}
	}
	if syncPlan != nil && syncPlan.Behind > 0 {
		cand.modelCache = filepath.Join(s.store.DataDir(), "merge-model")
		if err := mergeReleaseTree(ctx, cand, groups, req, syncPlan, pf); err != nil {
			return nil, err
		}
	}
	if syncPlan != nil && syncPlan.Behind == 0 {
		for _, path := range selected {
			if isReleasePage(path) && isExtensionPage(pf, req, path) && !strings.Contains(changeByPath[path].Status, "D") {
				if err := validateReleasePage(cand.Work, path); err != nil {
					return nil, err
				}
			}
		}
	}
	if syncPlan != nil && (len(selected) == 0 || syncPlan.Behind > 0) {
		if err := syncPlan.checkReleaseContent(ctx, cand, pf.config, len(selected) > 0); err != nil {
			return nil, err
		}
	}
	if shouldWriteVersions(req) {
		if err := applyPlannedVersions(ctx, cand, pf, req, groups); err != nil {
			return nil, err
		}
	}
	tree, err := isolatedGit(ctx, cand, "write-tree")
	if err != nil {
		return nil, &Error{Code: "candidate_failed", Message: "无法写入候选树"}
	}
	cand.TreeHash = strings.TrimSpace(tree)
	keep = true
	return cand, nil
}

func (change FileChange) isCopy() bool {
	return change.OldPath != "" && strings.Contains(change.Status, "C")
}

func applySelectedChange(ctx context.Context, cand *releaseCandidate, repo string, change FileChange) error {
	path, err := secureCandidateRel(change.Path)
	if err != nil {
		return err
	}
	// A copy and a rename both have a source path in git status -z. Only a
	// rename removes it. Keep the test directory and the isolated index equal.
	remove := change.OldPath
	deleted := strings.Contains(change.Status, "D") && remove == ""
	if deleted {
		remove = path
	}
	if remove != "" && !change.isCopy() {
		old, err := secureCandidateRel(remove)
		if err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(cand.Work, filepath.FromSlash(old))); err != nil && !os.IsNotExist(err) {
			return &Error{Code: "candidate_failed", Message: "无法在候选目录中移除 " + old}
		}
		if _, err := isolatedGit(ctx, cand, "update-index", "--force-remove", "--", old); err != nil {
			return &Error{Code: "candidate_failed", Message: "无法在候选索引中移除 " + old}
		}
		if deleted {
			return nil
		}
	}
	if err := copyWorktreeFile(ctx, repo, cand.Work, path); err != nil {
		return err
	}
	return stageCandidateBlob(ctx, cand, path)
}

func copyWorktreeFile(ctx context.Context, repo, work, rel string) error {
	src, err := secureProjectPath(repo, rel, false)
	if err != nil {
		return &Error{Code: "invalid_path", Message: "无法安全读取选中文件：" + rel + "：" + err.Error()}
	}
	dest := filepath.Join(work, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	// A selected change can replace a file previously materialized from HEAD.
	if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
		return err
	}
	err = readStableSource(ctx, src, func(file *os.File, info os.FileInfo) error {
		return copySource(ctx, file, info, dest, nil, nil)
	})
	if err != nil {
		return &Error{Code: "candidate_failed", Message: "无法读取选中文件：" + rel}
	}
	return nil
}

func (p *executionPlan) candidateVersionGroups(pf *Preflight) []planVersionGroup {
	if p.usesConfiguredVersionGroups() {
		return p.VersionGroups
	}
	return []planVersionGroup{{ID: "repository", VersionFiles: legacyVersionFiles(pf.VersionFiles)}}
}

func applyPlannedVersions(ctx context.Context, cand *releaseCandidate, pf *Preflight, req CandidateRequest, groups []planVersionGroup) error {
	requested := map[string]string{}
	for _, item := range req.Versions {
		requested[item.VersionGroupID] = item.TargetVersion
	}
	if len(groups) == 1 && len(req.SelectedTargets) == 0 && requested[groups[0].ID] == "" {
		requested[groups[0].ID] = requested["repository"]
	}
	for _, group := range groups {
		version := strings.TrimSpace(requested[group.ID])
		if version == "" {
			version = plannedVersion(req, pf, group.ID, len(groups))
		}
		if version == "" {
			continue
		}
		if err := writeCandidateVersionFiles(ctx, cand, group.VersionFiles, version); err != nil {
			return err
		}
	}
	return nil
}

func plannedVersion(req CandidateRequest, pf *Preflight, groupID string, groupCount int) string {
	if groupID == "" {
		groupID = "repository"
	}
	if groupID != "" {
		for _, item := range req.Versions {
			if item.VersionGroupID == groupID && strings.TrimSpace(item.TargetVersion) != "" {
				return strings.TrimSpace(item.TargetVersion)
			}
		}
	}
	if v := strings.TrimSpace(req.TargetVersion); v != "" && (groupID == "" || groupCount == 1) {
		return v
	}
	if pf != nil && pf.SuggestedVersions[groupID] != "" {
		return pf.SuggestedVersions[groupID]
	}
	if pf != nil && strings.TrimSpace(pf.SuggestedVersion) != "" && (groupID == "" || groupCount == 1) {
		return strings.TrimSpace(pf.SuggestedVersion)
	}
	return ""
}

func writeCandidateVersionFiles(ctx context.Context, cand *releaseCandidate, files []releaseconfig.VersionFile, version string) error {
	originals := map[string][]byte{}
	for _, file := range files {
		abs, err := secureProjectPath(cand.Work, file.Path, false)
		if err != nil {
			return &Error{Code: "version_file_invalid", Message: "候选版本文件路径无效：" + file.Path}
		}
		raw, err := os.ReadFile(abs)
		if err != nil {
			return &Error{Code: "version_file_invalid", Message: "候选版本中缺少版本文件：" + file.Path}
		}
		originals[abs] = raw
	}
	for _, file := range files {
		abs := filepath.Join(cand.Work, filepath.FromSlash(file.Path))
		after, err := configuredVersionBytes(cand.Work, file, originals[abs], originals, version)
		if err != nil {
			return err
		}
		if err := checkVersionEdit(file, originals[abs], after, version); err != nil {
			return err
		}
		if err := os.WriteFile(abs, after, 0o644); err != nil {
			return err
		}
		if err := stageCandidateBlob(ctx, cand, file.Path); err != nil {
			return &Error{Code: "candidate_failed", Message: "无法将计划版本文件加入候选：" + file.Path}
		}
		cand.VersionFiles[filepath.ToSlash(file.Path)] = true
	}
	return nil
}

func shouldWriteVersions(req CandidateRequest) bool {
	if strings.EqualFold(strings.TrimSpace(req.Intent), IntentSaveProgress) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(req.VersionMode), VersionModeUnchanged) {
		return false
	}
	if req.CreateTag != nil && !*req.CreateTag {
		return false
	}
	return true
}

const lfsHeader = "version https://git-lfs.github.com/spec/v1\n"

func isLFSPointer(raw []byte) bool {
	return bytes.HasPrefix(raw, []byte(lfsHeader))
}

func secureCandidateRel(rel string) (string, error) {
	rel = filepath.ToSlash(rel)
	if !filepath.IsLocal(filepath.FromSlash(rel)) || strings.Contains(rel, ":") {
		return "", &Error{Code: "invalid_path", Message: "路径无效"}
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean == "." || clean != rel {
		return "", &Error{Code: "invalid_path", Message: "路径不能跳出候选目录：" + rel}
	}
	return clean, nil
}

func resolveGitDir(ctx context.Context, repo string) (string, error) {
	out, err := gitOutput(ctx, repo, "rev-parse", "--absolute-git-dir")
	if err != nil || strings.TrimSpace(out) == "" {
		return "", &Error{Code: "not_repository", Message: "无法解析 Git 目录；独立 worktree 的 .git 文件不受支持时请改用仓库根目录"}
	}
	return strings.TrimSpace(out), nil
}

func gitOutput(ctx context.Context, repo string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	raw, err := cmd.Output()
	return strings.TrimSpace(string(raw)), err
}

func isolatedGit(ctx context.Context, cand *releaseCandidate, args ...string) (string, error) {
	gitDir := cand.GitDir
	if gitDir == "" {
		gitDir = filepath.Join(cand.RepoRoot, ".git")
	}
	all := append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + filepath.Join(cand.Dir, "no-hooks"), "-c", "core.splitIndex=false", "--git-dir", gitDir, "--work-tree", cand.Work}, args...)
	cmd := exec.CommandContext(ctx, "git", all...)
	cmd.Dir = cand.Work
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_INDEX_FILE="+cand.Index,
		"GIT_DIR="+gitDir,
		"GIT_WORK_TREE="+cand.Work,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := strings.TrimRight(stdout.String(), "\r\n")
	if err != nil {
		out += stderr.String()
	}
	return out, err
}

func listCandidateFiles(ctx context.Context, work string) ([]string, error) {
	out := []string{}
	err := filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(work, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if projectpath.IsLink(info) {
			return &Error{Code: "symlink_unsupported", Message: "候选版本暂不支持符号链接：" + rel}
		}
		if d.IsDir() {
			if rel == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		out = append(out, rel)
		return nil
	})
	sort.Strings(out)
	return out, err
}

func candidateFingerprint(head string, selected []string, req CandidateRequest, cfg *releaseconfig.Config, tree string, scan *candidateScan) (string, error) {
	parts := []string{head, tree, strings.Join(selected, "\x00")}
	if cfg != nil {
		raw, err := json.Marshal(struct {
			Rules    []releaseconfig.FileRule     `json:"rules"`
			Profiles []releaseconfig.CheckProfile `json:"profiles"`
			Targets  []releaseconfig.Target       `json:"targets"`
			Groups   []releaseconfig.VersionGroup `json:"groups"`
		}{cfg.FileRules, cfg.CheckProfiles, cfg.Targets, cfg.VersionGroups})
		if err != nil {
			return "", err
		}
		parts = append(parts, string(raw))
	}
	plan, err := json.Marshal(struct {
		SkipChecks    bool
		Intent        string
		VersionMode   string
		BuildMode     string
		TargetVersion string
		CreateTag     *bool
		PushRemote    *bool
		Versions      []ReleaseVersionInput
		Targets       []store.ReleaseTargetSelection
	}{req.SkipChecks, req.Intent, req.VersionMode, req.BuildMode, req.TargetVersion, req.CreateTag, req.PushRemote, req.Versions, append([]store.ReleaseTargetSelection{}, req.SelectedTargets...)})
	if err != nil {
		return "", err
	}
	parts = append(parts, string(plan))
	for _, rel := range scan.paths {
		parts = append(parts, rel, scan.content[rel])
	}
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:]), nil
}

func newCandidateID() string {
	return fmt.Sprintf("cand-%d", time.Now().UnixNano())
}

func (c *releaseCandidate) cleanup() {
	if c != nil && c.scratch != nil {
		_ = c.scratch.cleanup()
		return
	}
	if c == nil || c.Dir == "" {
		return
	}
	base := filepath.Base(c.Dir)
	if !strings.HasPrefix(base, "rundock-candidate-") {
		return
	}
	abs, err := filepath.Abs(c.Dir)
	temp, errTemp := filepath.Abs(os.TempDir())
	if err != nil || errTemp != nil || !strings.EqualFold(filepath.Dir(abs), temp) {
		return
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return
	}
	if projectpath.IsLink(info) {
		_ = os.Remove(abs)
		return
	}
	_ = os.RemoveAll(c.Dir)
}

func (s *Service) storeCandidate(cand *releaseCandidate) {
	s.candidatesMu.Lock()
	defer s.candidatesMu.Unlock()
	if s.candidates == nil {
		s.candidates = map[string]*releaseCandidate{}
	}
	// Replacement is handled before copying, under the repository reservation.
	// A project moved to another repository must not delete an active old tree.
	s.candidates[cand.ID] = cand
	cand.lastUsed = time.Now()
}

func (s *Service) lookupCandidate(id string) *releaseCandidate {
	s.candidatesMu.Lock()
	defer s.candidatesMu.Unlock()
	if s.candidates == nil {
		return nil
	}
	cand := s.candidates[id]
	if cand != nil {
		cand.lastUsed = time.Now()
	}
	return cand
}

func hasBlockingDependency(findings []DependencyFinding) bool {
	for _, finding := range findings {
		if finding.Blocked {
			return true
		}
	}
	return false
}

func applicableChecksReady(results []CheckResult) bool {
	applicable := 0
	for _, result := range results {
		if result.Status == CheckSkipped {
			continue
		}
		applicable++
		if result.Required && result.Status != CheckPassed && result.Status != CheckPending {
			return false
		}
	}
	return applicable > 0
}

func frozenTargetKinds(cfg *releaseconfig.Config, selections []store.ReleaseTargetSelection) []string {
	if cfg == nil {
		return nil
	}
	byID := map[string]releaseconfig.Target{}
	for _, target := range cfg.Targets {
		byID[target.ID] = target
	}
	out := []string{}
	seen := map[string]bool{}
	for _, selection := range selections {
		target, ok := byID[selection.TargetID]
		if !ok {
			continue
		}
		kind := strings.TrimSpace(target.Kind)
		if kind == "" || seen[kind] {
			continue
		}
		seen[kind] = true
		out = append(out, kind)
	}
	return out
}

func plannedCheckResults(profiles []releaseconfig.CheckProfile, targetKinds []string) []CheckResult {
	kindSet := map[string]bool{}
	for _, kind := range targetKinds {
		kindSet[strings.ToLower(strings.TrimSpace(kind))] = true
	}
	out := []CheckResult{}
	for _, profile := range profiles {
		if len(profile.TargetKinds) > 0 {
			ok := false
			for _, kind := range profile.TargetKinds {
				if kindSet[strings.ToLower(strings.TrimSpace(kind))] {
					ok = true
					break
				}
			}
			if !ok {
				out = append(out, CheckResult{ID: profile.ID, Name: profile.Name, Status: CheckSkipped, Reason: "目标限定检查不适用于本次范围", Required: profile.Required})
				continue
			}
		}
		if len(profile.OS) > 0 && !osAllowed(profile.OS) {
			status := CheckSkipped
			reason := "当前系统不是该检查声明的运行环境"
			if profile.Required {
				status = CheckUnverified
				reason = "当前系统无法运行必需检查，正式发布已阻断"
			}
			out = append(out, CheckResult{ID: profile.ID, Name: profile.Name, Status: status, Reason: reason, Required: profile.Required})
			continue
		}
		out = append(out, CheckResult{ID: profile.ID, Name: profile.Name, Status: CheckPending, Required: profile.Required})
	}
	return out
}

func (s *Service) ensureReleaseCandidate(ctx context.Context, appID string, req CreateRequest, selected []string, intent string, pf *Preflight) (*CandidateView, error) {
	cand := s.lookupCandidate(req.CandidateID)
	if cand == nil || cand.AppID != appID {
		return nil, &Error{Code: "candidate_not_found", Message: "候选版本不存在或已失效"}
	}
	cand.mu.Lock()
	defer cand.mu.Unlock()
	if cand.Intent != intent {
		return nil, &Error{Code: "candidate_stale", Message: "本次目的已改变，请重新创建候选版本"}
	}
	request := candidateRequestFromCreate(req, intent)
	if !samePath(cand.RepoRoot, pf.RepoRoot) || (pf.config != nil && candidateBinding(request, pf, pf.config) != cand.Binding) {
		return nil, &Error{Code: "candidate_stale", Message: "发布配置已变化，请重新检查候选版本"}
	}
	if err := s.validateCandidateBinding(ctx, cand, request); err != nil {
		return nil, err
	}
	view := &cand.View
	if len(view.SensitiveFindings) > 0 {
		return nil, &Error{Code: "sensitive_content", Message: "候选版本含有高可信敏感内容，已脱敏阻断，不能提交或发布"}
	}
	if intent == IntentFormal && hasBlockingDependency(view.DependencyFindings) {
		return nil, &Error{Code: "missing_dependency", Message: "候选版本缺少确定的配套文件，或引用了不能自动加入的本地/敏感内容"}
	}
	if intent == IntentFormal && !candidateReleaseReady(view, req.SkipChecks) {
		if unresolved := unresolvedReview(view.Classifications, selectedSet(selected), req.ManualDecisions); len(unresolved) > 0 {
			return nil, &Error{Code: "review_required", Message: "存在需要确认的文件，正式发布前请记录纳入或排除决定"}
		}
		if view.MutationDetected {
			return nil, &Error{Code: "check_changed_tree", Message: "检查命令修改了候选源内容，必须重新验证"}
		}
		if view.Status == CheckFailed {
			return nil, &Error{Code: "checks_failed", Message: "必需检查失败，不能正式发布"}
		}
		if view.Status == CheckUnverified || view.Status == CheckCancelled || view.Status == CheckPending {
			return nil, &Error{Code: "checks_unverified", Message: "候选版本尚未通过内容绑定检查，不能正式发布"}
		}
		return nil, &Error{Code: "candidate_not_accepted", Message: "正式发布必须使用已验收且内容未变化的候选版本"}
	}
	if intent == IntentSaveProgress && (view.Status != "ready" || !view.CanSaveProgress) {
		return nil, &Error{Code: "candidate_not_accepted", Message: "候选尚未就绪或已取消，请重新检查"}
	}
	if cand.Fingerprint == "" || cand.TreeHash == "" {
		return nil, &Error{Code: "candidate_not_accepted", Message: "候选版本指纹缺失"}
	}
	return cloneView(*view), nil
}

// Hold cand.mu from this check until the final index replacement. A concurrent
// cancellation must not slip between validation and the Git transaction.
func (cand *releaseCandidate) verifyPlan(plan *executionPlan) error {
	if cand.Intent != plan.Intent {
		return &Error{Code: "candidate_stale", Message: "发布意图已变化"}
	}
	if plan.Intent == IntentSaveProgress && (cand.View.Status != "ready" || !cand.View.CanSaveProgress) {
		return &Error{Code: "candidate_not_accepted", Message: "进度候选已取消或不可保存"}
	}
	if plan.Intent == IntentFormal && !candidateReleaseReady(&cand.View, plan.SkipChecks) {
		return &Error{Code: "candidate_not_accepted", Message: "正式发布必须使用已检查通过的验收候选"}
	}
	if plan.CandidateFingerprint != "" && cand.Fingerprint != plan.CandidateFingerprint {
		return &Error{Code: "candidate_stale", Message: "候选版本与当前内容不一致，请重新检查"}
	}
	if plan.CandidateTreeHash != "" && cand.TreeHash != plan.CandidateTreeHash {
		return &Error{Code: "candidate_stale", Message: "候选树已变化，不能提交未再验证的内容"}
	}
	return nil
}

func candidateReleaseReady(view *CandidateView, skip bool) bool {
	if view.Sync != nil && view.Sync.Resolution != nil && len(view.Sync.Resolution.Conflicts) != 0 {
		if skip || !resolutionChecksPassed(view.Sync.Resolution, view.CheckResults) {
			return false
		}
	}
	return view.Accepted && view.ChecksSkipped == skip && ((!skip && view.Status == CheckPassed) || (skip && view.Status == CheckSkipped))
}

func selectedSet(paths []string) map[string]bool {
	out := map[string]bool{}
	for _, path := range paths {
		out[filepath.ToSlash(path)] = true
	}
	return out
}

func boolPtr(v bool) *bool { return &v }

func osAllowed(values []string) bool {
	if len(values) == 0 {
		return true
	}
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "any" || value == runtime.GOOS {
			return true
		}
	}
	return false
}
