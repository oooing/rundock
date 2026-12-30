package publisher

import (
	"context"
	"strings"
	"time"

	"github.com/launcher-sidecar/internal/store"
)

func retryAllowed(run *store.ReleaseRun) bool {
	return run != nil && !IsLocalBuild(run) && run.Status == "failed" && run.CommitSHA != "" && retryableStage(run.Stage) && run.ErrorCode != "build_changed_tree"
}

// The view and the command apply the same frozen-plan checks. Viewing a
// historical release must not extend its temporary workspace's lifetime.
func (s *Service) retryPrerequisites(run *store.ReleaseRun, plan *executionPlan) error {
	if !retryAllowed(run) {
		return &Error{Code: "release_not_retryable", Message: "该失败阶段不能直接重试，请重新执行发布预检"}
	}
	if plan == nil || strings.HasPrefix(run.Stage, "target_") && len(plan.Targets) == 0 {
		return &Error{Code: "execution_plan_invalid", Message: "冻结的发布执行计划无法用于重试"}
	}
	if plan.hasDelivery() {
		if !s.sealedDeliveryReady(run, plan) {
			return &Error{Code: "delivery_not_sealed", Message: "产物尚未完整封存，或封存清单已损坏；请重新预检并构建，不能直接继续发布"}
		}
		return nil
	}
	if run.CreateTag && (preTargetRetryStage(run.Stage) || run.Stage == "tagging" || retryNeedsGitUpload(run, plan)) {
		if err := validateFrozenTagPlan(plan); err != nil {
			return err
		}
	}
	if plan.needsCandidate(!preTargetRetryStage(run.Stage)) {
		s.candidatesMu.Lock()
		exists := s.candidates[plan.CandidateID] != nil
		s.candidatesMu.Unlock()
		if !exists {
			return &Error{Code: "candidate_not_found", Message: "隔离候选已失效，请重新检查后开始新发布"}
		}
	}
	return nil
}

func (s *Service) Retry(runID string, requests ...RetryRequest) (*store.ReleaseRun, error) {
	run, err := s.store.GetReleaseRun(runID)
	if err != nil || run == nil {
		return nil, &Error{Code: "release_not_found", Message: "发布记录不存在"}
	}
	if IsLocalBuild(run) {
		return nil, &Error{Code: "local_build_not_retryable", Message: "本地构建请开始新构建；已保存产物仍可取回"}
	}
	if !s.reserve(run.RepoRoot) {
		return nil, &Error{Code: "release_in_progress", Message: "该仓库已有发布任务正在执行"}
	}
	repo := run.RepoRoot
	accepted := false
	defer func() {
		if !accepted {
			s.release(repo)
		}
	}()
	// Read after reserving: another worker may have completed since the first read.
	run, err = s.store.GetReleaseRun(runID)
	if err != nil {
		return nil, err
	}
	if run == nil || run.RepoRoot != repo {
		return nil, &Error{Code: "release_not_retryable", Message: "该失败阶段不能直接重试，请重新执行发布预检"}
	}
	plan, _ := parseExecutionPlan(run.ExecutionPlan)
	if err := s.retryPrerequisites(run, plan); err != nil {
		return nil, err
	}
	if !plan.hasDelivery() {
		confirmed := len(requests) > 0 && requests[0].ExternalActionsConfirmed

		states, err := s.store.ReleaseTargetRuns(run.ID)
		if err != nil {
			return nil, err
		}
		if targets := retryCustomExternalTargets(run, plan, states); len(targets) > 0 && !confirmed {
			return nil, &Error{Code: "external_actions_confirmation_required", Message: "重试将重新执行这些操作，可能再次更新线上服务：" + strings.Join(targets, "、")}
		}
		// Reject an invalid local workspace before any branch or tag can be pushed.
		if _, problem := s.targetCandidate(context.Background(), plan, !preTargetRetryStage(run.Stage)); problem != nil {
			return nil, problem
		}
		commitCtx, cancelCommit := commandContext(context.Background(), 10*time.Second)
		commitErr := s.ensureFrozenCommit(commitCtx, run)
		cancelCommit()
		if commitErr != nil {
			return nil, commitErr
		}
	}
	ctx, done := s.runContext(run.ID)
	if err := s.store.UpdateReleaseRun(run.ID, "queued", run.Stage, run.CommitSHA, "", "", false); err != nil {
		done()
		return nil, err
	}
	accepted = true
	run.Status, run.ErrorCode, run.ErrorMessage, run.FinishedAt = "queued", "", "", nil
	worker := *run
	go s.retry(ctx, done, &worker, plan)
	return run, nil
}

func (s *Service) retry(ctx context.Context, done func(), run *store.ReleaseRun, plan *executionPlan) {
	defer s.release(run.RepoRoot)
	defer s.finishReleaseCandidate(run)
	defer done()
	release := releaseExecution{service: s, ctx: ctx, run: run, plan: plan, started: time.Now(), retry: true}
	sealed := plan.hasDelivery()
	rebuild := preTargetRetryStage(run.Stage)
	resumeGit := sealed || retryNeedsGitUpload(run, plan)
	if sealed {
		// A sealed delivery can be resumed even after HEAD advanced. Never
		// rebuild or execute a custom target while resuming those artifacts.
		if !release.step("delivery_preflight") {
			return
		}
		if err := s.deliveryPreflight(ctx, run); err != nil {
			release.failWith("delivery_preflight", "", err)
			return
		}
	} else {
		if err := s.ensureFrozenCommit(ctx, run); err != nil {
			release.failWith(run.Stage, "release_commit_changed", err)
			return
		}
		if rebuild && !release.targets(false) {
			return
		}
	}

	if run.CreateTag && (sealed || rebuild || run.Stage == "tagging") {
		if !release.step("tagging") || !release.verifyTags("tagging", true) {
			return
		}
	} else if resumeGit && !release.verifyTags("pushing_tag", true) {
		return
	}
	if resumeGit {
		// Validate before remote mutation and revalidate after the network
		// round trip, even if the remote already contains every tag.
		if !sealed && !release.step(run.Stage) {
			return
		}
		s.log(run.ID, "event", "正在自动核对上传结果，已上传的内容会跳过")
		states, err := s.inspectRetryRemotes(ctx, run, plan)
		if err != nil {
			release.failWith(release.stage, "remote_check_failed", err)
			return
		}
		if !sealed {
			if err := s.ensureFrozenCommit(ctx, run); err != nil {
				release.failWith(run.Stage, "release_commit_changed", err)
				return
			}
		}
		if !release.verifyTags(release.stage, true) || !release.push(states) {
			return
		}
	}
	if !sealed && (rebuild || run.Stage == "tagging" || resumeGit || postTargetRetryStage(run.Stage)) {
		if !release.targets(true) {
			return
		}
	}
	release.complete()
}

func retryableStage(stage string) bool {
	return deliveryStage(stage) || preTargetRetryStage(stage) || postTargetRetryStage(stage) || stage == "tagging" || stage == "pushing_branch" || stage == "pushing_tag"
}

func preTargetRetryStage(stage string) bool {
	return stage == "building_targets" || stage == "target_check" || stage == "target_build" || stage == "target_package"
}

func postTargetRetryStage(stage string) bool {
	return stage == "publishing_targets" || stage == "target_publish" || stage == "target_deploy"
}
