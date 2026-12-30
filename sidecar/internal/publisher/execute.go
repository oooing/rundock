package publisher

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
)

func (s *Service) execute(ctx context.Context, done func(), run *store.ReleaseRun, pf *Preflight, selected []string, message, checkCommand string) {
	defer s.release(run.RepoRoot)
	defer s.finishReleaseCandidate(run)
	defer done()
	committed := false
	stagedByTool := false
	originals := map[string][]byte{}
	expectedVersionWrites := map[string][]byte{}
	plan, planErr := parseExecutionPlan(run.ExecutionPlan)
	configuredVersionFiles := []releaseconfig.VersionFile{}
	versionFiles := []string{}
	if run.CreateTag {
		if planErr == nil && plan.usesConfiguredVersionGroups() {
			configuredVersionFiles = plan.versionFiles()
			for _, file := range configuredVersionFiles {
				versionFiles = append(versionFiles, file.Path)
			}
		} else {
			versionFiles = pf.VersionFiles
		}
	}
	stagePaths := dedupe(append(append([]string{}, selected...), versionFiles...))
	release := releaseExecution{service: s, ctx: ctx, run: run, plan: plan, started: time.Now()}
	fail := release.fail
	release.rollback = func() {
		if committed {
			return
		}
		if stagedByTool && len(stagePaths) > 0 {
			// A cancelled job still owns its exact paths until rollback finishes.
			cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			s.unstageExactPaths(cleanup, run.RepoRoot, stagePaths)
			cancel()
		}
		for _, path := range restoreFilesSafely(originals, expectedVersionWrites) {
			s.log(run.ID, "stderr", "版本文件在发布期间又被修改，已保留现场且未自动覆盖："+path)
		}
	}
	if !release.step("preparing") {
		return
	}
	if planErr != nil {
		fail("preparing", "execution_plan_invalid", "冻结的发布执行计划无法读取")
		return
	}
	if run.PushRemote {
		if checker, ok := s.runner.(networkReadyRunner); ok {
			checkCtx, cancel := commandContext(ctx, remotePreflightTimeout)
			notice, err := checker.CheckNetwork(checkCtx, run.RepoRoot, run.RemoteName)
			if err != nil {
				issue := remoteFailure(checkCtx, "连接代码仓库", err.Error(), err)
				cancel()
				fail("preparing", issue.Code, issue.Message)
				return
			}
			cancel()
			if notice != "" {
				s.log(run.ID, "event", notice)
			}
		}
		if plan.Sync != nil {
			if err := s.verifyReleaseSync(ctx, run, plan.Sync); err != nil {
				release.failWith("preparing", "remote_check_failed", err)
				return
			}
			if plan.Sync.Behind > 0 {
				s.log(run.ID, "event", "使用已验收的合并副本，本地分支和未提交的文件保持不变。")
			}
		} else if issue := s.checkReleaseBranch(ctx, run, plan, pf.HeadSHA); issue != nil {
			fail("preparing", issue.Code, issue.Message)
			return
		}
	}
	if plan.hasDelivery() {
		if !release.step("delivery_connecting") {
			return
		}
		if err := s.preflightDeliveryBuild(ctx, run, plan); err != nil {
			release.failWith("delivery_connecting", "", err)
			return
		}
	}
	if paths, diagnosticsErr := s.untrackedDiagnosticsPaths(ctx, run.RepoRoot, stagePaths); diagnosticsErr != nil {
		fail("preparing", "git_status_failed", "无法确认诊断目录中的提交文件是否已被 Git 跟踪")
		return
	} else if len(paths) > 0 {
		fail("preparing", "diagnostics_path_untracked", "诊断目录中的未跟踪文件不能加入发布提交："+strings.Join(paths, "、"))
		return
	}
	currentHead, headErr := s.git(ctx, run.RepoRoot, "rev-parse", "HEAD")
	currentStatus, statusErr := s.gitRaw(ctx, run.RepoRoot, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	changes := parseChanges(currentStatus)
	hashes, hashErr := fileHashesContext(ctx, run.RepoRoot, changes, nil)
	if headErr != nil || statusErr != nil || hashErr != nil || statusFingerprintWithHashes(currentHead, currentStatus, changes, hashes) != pf.StatusFingerprint {
		fail("preparing", "status_changed", "仓库内容已变化，请重新检查后再发布")
		return
	}
	if plan.CandidateID != "" {
		if plan.SkipChecks {
			s.log(run.ID, "event", "本次已跳过发布前检查，使用冻结的文件范围提交")
		} else {
			s.log(run.ID, "event", "使用已验收候选树提交，不改写工作区未选中文件")
		}
	} else if run.CreateTag {
		if !release.step("versioning") {
			return
		}
		var err error
		if plan.usesConfiguredVersionGroups() {
			for _, group := range plan.VersionGroups {
				version, ok := plan.releaseVersionForGroup(group.ID)
				if !ok {
					err = fmt.Errorf("版本组 %s 缺少本次版本", group.ID)
					break
				}
				groupOriginals, updateErr := updateConfiguredVersionFiles(run.RepoRoot, group.VersionFiles, version.TargetVersion)
				for path, content := range groupOriginals {
					originals[path] = content
				}
				for path, content := range expectedConfiguredVersionWrites(run.RepoRoot, group.VersionFiles, groupOriginals, version.TargetVersion) {
					expectedVersionWrites[path] = content
				}
				if updateErr != nil {
					err = updateErr
					break
				}
			}
		} else {
			originals, err = updateVersionFiles(run.RepoRoot, versionFiles, run.TargetVersion)
			expectedVersionWrites = expectedLegacyVersionWrites(run.RepoRoot, versionFiles, originals, run.TargetVersion)
		}
		if err != nil {
			fail("versioning", "version_update_failed", err.Error())
			return
		}
	} else {
		s.log(run.ID, "event", "本次未创建版本 Tag，跳过版本文件更新")
	}

	if !release.step("checking") {
		return
	}
	if plan.CandidateID == "" && plan.BuildMode != "github" && strings.TrimSpace(checkCommand) != "" {
		checkBaseline, baselineErr := s.worktreeSnapshot(ctx, run.RepoRoot)
		if baselineErr != nil {
			fail("checking", "git_status_failed", "无法记录发布前检查的仓库状态")
			return
		}
		checkCtx, cancel := commandContext(ctx, 10*time.Minute)
		out, checkErr := runCheckCommand(checkCtx, s.runner, run.RepoRoot, checkCommand)
		cancel()
		if strings.TrimSpace(out) != "" {
			s.log(run.ID, "stdout", redact(out))
		}
		if checkErr != nil {
			fail("checking", "checks_failed", "发布前检查命令失败")
			return
		}
		afterCheck, statusErr := s.worktreeSnapshot(ctx, run.RepoRoot)
		if statusErr != nil {
			fail("checking", "git_status_failed", "无法检查发布前命令执行后的仓库状态")
			return
		}
		if ok, changed := verifyBuildSideEffects(checkBaseline, afterCheck, nil); !ok {
			fail("checking", "check_changed_tree", "发布前检查命令修改了仓库内容："+strings.Join(changed, "、"))
			return
		}
	}
	if len(plan.Targets) > 0 {
		if err := s.executeTargetChecks(ctx, run, plan); err != nil {
			release.failWith("target_check", "target_execution_failed", err)
			return
		}
	}
	checkedHead, checkedHeadErr := s.git(ctx, run.RepoRoot, "rev-parse", "HEAD")
	if checkedHeadErr != nil || checkedHead != pf.HeadSHA {
		fail("checking", "release_commit_changed", "发布前检查命令改变了 Git 提交，已停止发布")
		return
	}

	if !release.step("committing") {
		return
	}
	var sha string
	if plan.CandidateID != "" {
		committedSHA, commitErr := s.commitAcceptedCandidate(ctx, run, plan, pf, message)
		if commitErr != nil {
			if committedSHA != "" {
				run.CommitSHA = committedSHA
				committed = true
			}
			release.failWith("committing", "commit_failed", commitErr)
			return
		}
		sha = committedSHA
	} else {
		if len(stagePaths) > 0 {
			args := append([]string{"add", "--"}, stagePaths...)
			stagedByTool = true
			if out, err := s.git(ctx, run.RepoRoot, args...); err != nil {
				fail("committing", "git_add_failed", redact(out))
				return
			}
		}
		_, diffErr := s.git(ctx, run.RepoRoot, "diff", "--cached", "--quiet")
		if diffErr != nil {
			if out, err := s.git(ctx, run.RepoRoot, "commit", "-m", message); err != nil {
				fail("committing", "commit_failed", redact(out))
				return
			}
		}
		var err error
		sha, err = s.git(ctx, run.RepoRoot, "rev-parse", "HEAD")
		if err != nil {
			fail("committing", "commit_failed", "无法读取发布提交")
			return
		}
	}
	run.CommitSHA = sha
	committed = true
	if !release.checkpoint() || !release.targets(false) {
		return
	}
	if plan.hasUndeliveredLocalArtifacts() {
		if !release.step("local_saving") {
			return
		}
		if err := s.sealUndeliveredLocalArtifacts(ctx, run, plan); err != nil {
			release.failWith("local_saving", "local_artifact_save_failed", err)
			return
		}
	}
	if plan.hasDelivery() {
		if !release.step("delivery_preparing") {
			return
		}
		var beforeVerification worktreeSnapshot
		if plan.CandidateID != "" {
			var err error
			beforeVerification, err = s.worktreeSnapshot(ctx, run.RepoRoot)
			if err != nil {
				fail("delivery_preparing", "git_status_failed", "无法检查产物验证前的工作区状态")
				return
			}
		}
		if err := s.sealDeliveries(ctx, run, plan); err != nil {
			release.failWith("delivery_preparing", "", err)
			return
		}
		if !release.step("delivery_preflight") {
			return
		}
		if err := s.deliveryPreflight(ctx, run); err != nil {
			release.failWith("delivery_preflight", "", err)
			return
		}
		if beforeVerification != nil {
			after, err := s.worktreeSnapshot(ctx, run.RepoRoot)
			if err != nil {
				fail("delivery_preflight", "git_status_failed", "无法检查上传前的工作区状态")
				return
			}
			if ok, changed := verifyBuildSideEffects(beforeVerification, after, nil); !ok {
				fail("delivery_preflight", "build_changed_tree", worktreeChangedMessage(changed))
				return
			}
		}
	}
	if run.CreateTag && (!release.step("tagging") || !release.verifyTags("tagging", false)) {
		return
	}
	if run.PushRemote {
		if !release.push(nil) {
			return
		}
	} else {
		s.log(run.ID, "event", "已保存在本机，未上传远程仓库")
	}
	if release.targets(true) {
		release.complete()
	}
}
