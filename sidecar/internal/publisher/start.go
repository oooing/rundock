package publisher

import (
	"context"
	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
	"strings"
	"time"
)

func (s *Service) Start(ctx context.Context, appID string, req CreateRequest) (*store.ReleaseRun, error) {
	req.CandidateID = strings.TrimSpace(req.CandidateID)
	if previous, err := s.store.ReleaseForCandidate(appID, req.CandidateID); err != nil {
		return nil, err
	} else if previous != nil {
		return previous, nil
	}
	profile, err := s.store.GetReleaseProfile(appID)
	if err != nil {
		return nil, err
	}
	createTag := profile.CreateTag
	if req.CreateTag != nil {
		createTag = *req.CreateTag
	}
	pushRemote := false
	if req.PushRemote != nil {
		pushRemote = *req.PushRemote
	}
	intent := strings.TrimSpace(req.Intent)
	if intent != "" && intent != IntentFormal && intent != IntentSaveProgress {
		return nil, &Error{Code: "invalid_intent", Message: "发布意图必须是保存进度或正式发布"}
	}
	if intent == IntentSaveProgress {
		createTag = false
		req.VersionMode = VersionModeUnchanged
		req.BuildMode = BuildModeNone
		req.SelectedTargets = nil
		req.CreateTag = boolPtr(false)
	}
	checkConfig := createTag || len(req.SelectedTargets) > 0
	// Remote-aware candidates carry their own checked branch and version
	// snapshot. Legacy and local-only operations keep their original behavior.
	pf, err := s.preflight(ctx, appID, false, createTag, checkConfig)
	if err != nil {
		return nil, err
	}
	if req.PushRemote == nil {
		pushRemote = profile.SyncPolicy != "local" && githubRepository(pf.RemoteURL) != ""
		req.PushRemote = boolPtr(pushRemote)
	}
	if pushRemote && !contains(pf.Remotes, pf.RemoteName) {
		return nil, &Error{Code: "remote_missing", Message: "尚未配置上传位置。可以选择“仅提交到本机”先保存代码"}
	}
	if !pf.CanRelease {
		issue := pf.BlockingIssues[0]
		return nil, &Error{Code: issue.Code, Message: issue.Message}
	}
	if req.StatusFingerprint == "" || req.StatusFingerprint != pf.StatusFingerprint {
		return nil, &Error{Code: "status_changed", Message: "仓库内容已变化，请重新检查后再发布"}
	}
	if req.VersionMode == "" {
		req.VersionMode = pf.Profile.VersionMode
	}
	if req.VersionMode != "auto" && req.VersionMode != "manual" && req.VersionMode != VersionModeUnchanged {
		return nil, &Error{Code: "invalid_version_mode", Message: "版本方式必须是自动递增、手动设置或保持不变"}
	}
	selected, err := validateSelected(req.SelectedPaths, pf.Changes)
	if err != nil {
		return nil, err
	}
	selectedTargets, err := validateTargetSelections(req.SelectedTargets)
	if err != nil {
		return nil, err
	}
	if intent == "" {
		intent = IntentFormal
	}
	if intent == IntentSaveProgress && req.CandidateID == "" {
		req.SelectedPaths = selected
		prepared, err := s.PrepareCandidate(ctx, appID, candidateRequestFromCreate(req, intent))
		if err != nil {
			return nil, err
		}
		req.CandidateID = prepared.ID
	}
	// Pin the candidate before checking it. A concurrent preparation must not
	// discard this tree while we validate and freeze the operation.
	reserved := s.reserve(pf.RepoRoot)
	workerOwnsRepo := false
	defer func() {
		if reserved && !workerOwnsRepo {
			s.release(pf.RepoRoot)
		}
	}()
	if previous, err := s.store.ReleaseForCandidate(appID, req.CandidateID); err != nil || previous != nil {
		return previous, err
	}
	if !reserved {
		return nil, &Error{Code: "release_in_progress", Message: "该仓库已有发布任务正在执行"}
	}
	if intent == IntentFormal && req.CandidateID == "" {
		return nil, &Error{Code: "check_required", Message: "正式发布必须先构建并验收候选版本，不能省略候选标识或在发布时自动执行检查"}
	}
	candidateView, candErr := s.ensureReleaseCandidate(ctx, appID, req, selected, intent, pf)
	if candErr != nil {
		return nil, candErr
	}
	if requiresExternalActionsConfirmation(selectedTargets) && !req.ExternalActionsConfirmed {
		return nil, &Error{Code: "external_actions_confirmation_required", Message: "上传或部署会影响外部环境，请明确确认后再继续"}
	}
	plan := &executionPlan{SchemaVersion: executionPlanSchemaVersion, ConfigPath: releaseconfig.ManifestPath,
		VersionGroups: []planVersionGroup{}, Targets: []planTarget{}}
	if checkConfig {
		plan, err = s.planFromConfig(ctx, pf.config, pf.RepoRoot, selectedTargets)
		if err != nil {
			return nil, err
		}
	}
	plan.RemoteURL = pf.RemoteURL
	plan.PushRemote = &pushRemote
	plan.CandidateID = candidateView.ID
	plan.CandidateFingerprint = candidateView.Fingerprint
	plan.CandidateTreeHash = candidateView.TreeHash
	plan.Sync = candidateView.Sync
	if plan.Sync != nil {
		if !pushRemote || !createTag || plan.Sync.LocalHead != pf.HeadSHA {
			return nil, syncStale()
		}
		if err := s.verifyReleaseSync(ctx, &store.ReleaseRun{RepoRoot: pf.RepoRoot, RemoteName: pf.RemoteName, Branch: pf.Branch}, plan.Sync); err != nil {
			return nil, err
		}
		if err := plan.Sync.apply(pf); err != nil {
			return nil, err
		}
	}
	plan.Intent = intent
	plan.SkipChecks = req.SkipChecks
	if plan.SkipChecks {
		for i := range plan.Targets {
			plan.Targets[i].Steps.Check = ""
		}
	}
	if err := validateBuildMode(req.BuildMode, plan); err != nil {
		return nil, err
	}
	plan.BuildMode = req.BuildMode
	if err := validateDeliveryPlan(plan, createTag, pushRemote); err != nil {
		return nil, err
	}
	if (plan.requiresTagPush() || plan.requiresDispatch()) && !createTag {
		return nil, &Error{Code: "cloud_tag_required", Message: "所选云端构建由 Tag 触发，请开启“创建版本 Tag”"}
	}
	if createTag {
		if !req.ReleaseNotesConfirmed {
			return nil, &Error{Code: "release_notes_confirmation_required", Message: "请确认更新说明后再创建版本 Tag"}
		}
		notes, notesErr := normalizeReleaseNotes(req.ReleaseNotes)
		if notesErr != nil {
			return nil, notesErr
		}
		plan.ReleaseNotes = notes
		plan.ReleaseNotesConfirmed = true
		if pushRemote && plan.Automation != nil && (plan.Automation.Trigger == releaseconfig.AutomationTriggerTag || plan.requiresDispatch()) &&
			!strings.EqualFold(strings.TrimSpace(plan.Automation.ReleaseBranch), pf.Branch) {
			return nil, &Error{Code: "release_branch_mismatch", Message: "自动发布必须在分支 " + plan.Automation.ReleaseBranch + " 上执行"}
		}
	}
	if !pushRemote && plan.requiresGitPush() {
		return nil, &Error{Code: "remote_push_required", Message: "所选云端构建需要上传到远程仓库，请开启“提交后上传”"}
	}
	if err := plan.validateVersionScope(createTag); err != nil {
		return nil, err
	}
	requestedVersions := map[string]string{}
	for _, requested := range req.Versions {
		if requested.VersionGroupID == "" {
			return nil, &Error{Code: "invalid_version_group", Message: "版本组不能为空"}
		}
		if _, exists := requestedVersions[requested.VersionGroupID]; exists {
			return nil, &Error{Code: "invalid_version_group", Message: "版本组不能重复：" + requested.VersionGroupID}
		}
		requestedVersions[requested.VersionGroupID] = requested.TargetVersion
	}
	if len(plan.Targets) == 0 && len(plan.VersionGroups) == 1 {
		// The simple source-only UI calls this version "repository". Map it to
		// the sole configured group so custom version files remain authoritative.
		if repositoryVersion, ok := requestedVersions["repository"]; ok {
			if configuredVersion, exists := requestedVersions[plan.VersionGroups[0].ID]; exists && configuredVersion != repositoryVersion {
				return nil, &Error{Code: "invalid_version_group", Message: "仅提交代码时不能为同一版本组指定两个不同版本"}
			} else if !exists {
				requestedVersions[plan.VersionGroups[0].ID] = repositoryVersion
			}
			delete(requestedVersions, "repository")
		}
	}
	releaseVersions := []store.ReleaseVersion{}
	if createTag && plan.usesConfiguredVersionGroups() {
		selectedGroupIDs := map[string]bool{}
		for _, group := range plan.VersionGroups {
			selectedGroupIDs[group.ID] = true
			references, readErr := group.versionCandidates(pf.RepoRoot)
			if readErr != nil {
				return nil, &Error{Code: "version_file_invalid", Message: readErr.Error()}
			}
			if plan.Sync != nil {
				references = plan.Sync.withReferenceVersions(group.ID, references)
			}
			prefix := strings.TrimSpace(group.TagPrefix)
			if prefix == "" {
				prefix = group.ID
			}
			version := requestedVersions[group.ID]
			expectedVersion := version
			if expectedVersion == "" && len(plan.VersionGroups) == 1 {
				expectedVersion = req.TargetVersion
			}
			if req.VersionMode == "auto" {
				if plan.NamespacedTags {
					version = pf.SuggestedVersions[group.ID]
					if version == "" {
						_, latestVersion := latestTagForPrefix([]string{pf.LatestGroupTags[group.ID]}, prefix)
						version = nextPatch(append(references, latestVersion)...)
					}
				} else {
					version = suggestReleaseVersion(references, pf.LatestTag)
				}
			} else if version == "" && len(plan.VersionGroups) == 1 {
				version = req.TargetVersion
			}
			if req.VersionMode == "auto" && expectedVersion != "" && expectedVersion != version {
				return nil, versionPlanChanged(pf)
			}
			if plan.NamespacedTags {
				_, latestVersion := latestTagForPrefix([]string{pf.LatestGroupTags[group.ID]}, prefix)
				if err := validateNewVersion(version, append(references, latestVersion)); err != nil {
					return nil, err
				}
			} else if err := validateReleaseVersion(version, references, pf.LatestTag); err != nil {
				return nil, err
			}
			tag := "v" + version
			if plan.NamespacedTags {
				tag = prefix + "/v" + version
			}
			name := group.Name
			if name == "" {
				name = group.ID
			}
			releaseVersions = append(releaseVersions, store.ReleaseVersion{VersionGroupID: group.ID, VersionGroupName: name, TargetVersion: version, TagName: tag})
		}
		for groupID := range requestedVersions {
			if !selectedGroupIDs[groupID] {
				return nil, &Error{Code: "invalid_version_group", Message: "版本组未被本次发布选中：" + groupID}
			}
		}
	} else if createTag {
		for groupID := range requestedVersions {
			if groupID != "repository" {
				return nil, &Error{Code: "invalid_version_group", Message: "仅提交代码时只能设置项目版本，不能设置版本组：" + groupID}
			}
		}
		versionReferences := []string{}
		for _, file := range pf.VersionFiles {
			versionReferences = append(versionReferences, pf.CurrentVersions[file])
		}
		if plan.Sync != nil {
			versionReferences = plan.Sync.withReferenceVersions("repository", versionReferences)
		}
		version := req.TargetVersion
		if requested, ok := requestedVersions["repository"]; ok {
			version = requested
		}
		expectedVersion := version
		if req.VersionMode == "auto" {
			version = suggestReleaseVersion(versionReferences, pf.LatestTag)
			if expectedVersion != "" && expectedVersion != version {
				return nil, versionPlanChanged(pf)
			}
		}
		if err := validateReleaseVersion(version, versionReferences, pf.LatestTag); err != nil {
			return nil, err
		}
		releaseVersions = append(releaseVersions, store.ReleaseVersion{VersionGroupID: "repository", VersionGroupName: "项目版本", TargetVersion: version, TagName: "v" + version})
	}
	if !createTag && len(plan.Targets) > 0 {
		// No Tag/version write is requested, but commands and artifact patterns
		// still need the current version from the accepted build source.
		releaseVersions, err = s.freezeCurrentTargetVersions(ctx, plan)
		if err != nil {
			return nil, err
		}
	}
	plan.ReleaseVersions = releaseVersions
	if createTag {
		checkCtx, cancel := commandContext(ctx, 30*time.Second)
		defer cancel()
		for _, version := range releaseVersions {
			if _, err := s.git(checkCtx, pf.RepoRoot, "rev-parse", "--verify", "refs/tags/"+version.TagName); err == nil {
				return nil, &Error{Code: "tag_exists", Message: "本地已存在 tag：" + version.TagName}
			}
			if pushRemote && pf.remoteTags[version.TagName] != "" {
				return nil, &Error{Code: "tag_exists", Message: "远程已存在 tag：" + version.TagName}
			}
		}
	}
	targetVersion, tag := "", ""
	if len(releaseVersions) > 0 {
		targetVersion, tag = releaseVersions[0].TargetVersion, releaseVersions[0].TagName
	}
	message := strings.TrimSpace(req.CommitMessage)
	if message == "" {
		if createTag {
			message = "chore(release): " + strings.Join(releaseTagNames(releaseVersions), ", ")
		} else {
			message = "chore: publish updates"
		}
	}
	if pushRemote {
		urls, problem := s.pushDestinations(ctx, pf.RepoRoot, pf.RemoteName)
		if problem != nil {
			return nil, problem
		}
		plan.PushDestinationsHash = pushDestinationsHash(urls)
		if plan.Sync != nil && plan.PushDestinationsHash != plan.Sync.Destinations {
			return nil, destinationChanged()
		}
	}
	planJSON, err := plan.marshal()
	if err != nil {
		return nil, &Error{Code: "execution_plan_invalid", Message: "无法冻结发布执行计划"}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	run := &store.ReleaseRun{ID: app.NewRunID(), AppID: appID, RepoRoot: pf.RepoRoot, Branch: pf.Branch,
		RemoteName: pf.RemoteName, TargetVersion: targetVersion, TagName: tag, CreateTag: createTag, PushRemote: pushRemote, Versions: releaseVersions,
		SelectedTargets: selectedTargets, ExecutionPlan: planJSON, Status: "queued",
		Stage: "preparing", StatusFingerprint: pf.StatusFingerprint, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	jobCtx, done := s.runContext(run.ID)
	if err := s.store.CreateReleaseRun(run); err != nil {
		done()
		return nil, err
	}
	// Commit identifiers change in the worker, never in the HTTP response.
	workerOwnsRepo = true
	worker := *run
	go s.execute(jobCtx, done, &worker, pf, selected, message, pf.Profile.PreReleaseCommand)
	return run, nil
}

func versionPlanChanged(pf *Preflight) *Error {
	return &Error{Code: "version_plan_changed", Message: "版本建议已更新，请确认新版本后重试", Preflight: pf}
}
