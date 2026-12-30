package publisher

import (
	"context"
	"strings"
	"time"

	"github.com/launcher-sidecar/internal/delivery"
	"github.com/launcher-sidecar/internal/diagnostics"
	"github.com/launcher-sidecar/internal/store"
)

// A single worker owns an execution. The run's original stage stays frozen
// for retry decisions. Only the durable checkpoint advances between steps.
type releaseExecution struct {
	service               *Service
	ctx                   context.Context
	run                   *store.ReleaseRun
	plan                  *executionPlan
	started, stageStarted time.Time
	stage                 string
	retry                 bool
	rollback              func()
}

func (e *releaseExecution) stageOperation() string {
	if e.retry {
		return "release.retry_stage"
	}
	return "release.stage"
}

func (e *releaseExecution) finishStage(code, message string) {
	if e.stage == "" {
		return
	}
	event := diagnostics.Event{
		Kind: "performance", Severity: "info", Source: "release", Operation: e.stageOperation(),
		Stage: e.stage, Status: "succeeded", DurationMS: time.Since(e.stageStarted).Milliseconds(), Message: "发布阶段完成",
	}
	if e.retry {
		event.Message = "发布重试阶段完成"
	}
	if code != "" {
		event.Kind, event.Severity, event.Status = "error", "error", "failed"
		event.ErrorCode, event.Message = code, message
	}
	e.service.recordRelease(e.run, event)
}

func (e *releaseExecution) fail(stage, code, message string) {
	if e.stage == "" {
		e.stageStarted = e.started
	}
	e.stage = stage
	e.finishStage(code, message)
	if e.rollback != nil {
		e.rollback()
	}
	s, run := e.service, e.run
	s.log(run.ID, "error", message)
	if err := s.store.UpdateReleaseRun(run.ID, "failed", stage, run.CommitSHA, code, message, true); err != nil {
		s.recordRelease(run, diagnostics.Event{Kind: "error", Severity: "error", Source: "release", Operation: "release.checkpoint",
			Stage: stage, Status: "failed", ErrorCode: "release_state_failed", Message: redact(err.Error())})
	}
}

func (e *releaseExecution) failWith(stage, fallback string, err error) {
	switch typed := err.(type) {
	case *Error:
		e.fail(stage, typed.Code, typed.Message)
	case *tagOperationError:
		e.fail(stage, typed.Code, typed.Message)
	case *targetExecutionError:
		e.fail(typed.Stage, typed.Code, typed.Message)
	default:
		if deliveryStage(stage) {
			code, message := delivery.ErrorInfo(err)
			e.fail(stage, code, message)
			return
		}
		e.fail(stage, fallback, redact(err.Error()))
	}
}

// Never start a side effect if the preceding checkpoint was not saved.
func (e *releaseExecution) checkpoint() bool {
	run := e.run
	if e.ctx.Err() != nil {
		e.fail(e.stage, "release_cancelled", "发布已取消，已保存的产物和远端草稿将保留")
		return false
	}
	if err := e.service.store.UpdateReleaseRun(run.ID, "running", e.stage, run.CommitSHA, "", "", false); err != nil {
		e.fail(e.stage, "release_state_failed", "无法保存发布进度，已停止执行后续操作")
		return false
	}
	return true
}

func (e *releaseExecution) step(stage string) bool {
	e.finishStage("", "")
	e.stage, e.stageStarted = stage, time.Now()
	if !e.checkpoint() {
		return false
	}
	message := stageText(stage)
	if e.retry {
		message = "重试：" + message
	}
	e.service.log(e.run.ID, "event", message)
	e.service.recordRelease(e.run, diagnostics.Event{
		Kind: "release", Severity: "info", Source: "release", Operation: e.stageOperation(),
		Stage: stage, Status: "started", Message: message,
	})
	return true
}

func (e *releaseExecution) targets(postPush bool) bool {
	if len(e.plan.Targets) == 0 {
		return true
	}
	stage := "building_targets"
	if postPush {
		stage = "publishing_targets"
	}
	if !e.step(stage) {
		return false
	}
	if err := e.service.executeTargetPhase(e.ctx, e.run, e.plan, postPush); err != nil {
		e.failWith(stage, "target_execution_failed", err)
		return false
	}
	return true
}

func (e *releaseExecution) verifyTags(stage string, allowExisting bool) bool {
	if !e.run.CreateTag {
		return true
	}
	for _, version := range releaseVersionsForRun(e.run, e.plan) {
		if err := e.service.ensureFrozenTag(e.ctx, e.run, e.plan, version, allowExisting); err != nil {
			e.failWith(stage, "tag_failed", err)
			return false
		}
	}
	return true
}

// An ordinary push uses the named remote (including its configured proxy).
// If only a subset of the mirrors is missing this ref, repair only those.
func (e *releaseExecution) pushRef(states []retryRemoteState, tag string) bool {
	run := e.run
	urls, issue := e.service.frozenDestinations(e.ctx, run, e.plan)
	if issue != nil {
		e.failWith(e.stage, "remote_check_failed", issue)
		return false
	}
	pending := urls
	if states != nil {
		if len(states) != len(urls) {
			e.failWith(e.stage, "remote_check_failed", destinationChanged())
			return false
		}
		pending = nil
		for i, state := range states {
			present := state.branchUploaded
			if tag != "" {
				present = state.uploadedTags[tag]
			}
			if !present {
				pending = append(pending, urls[i])
			}
		}
	}
	ref, code, message := run.CommitSHA+":refs/heads/"+run.Branch, "push_branch_failed", "代码同步尚未确认，产物已保存"
	skip := "远端分支已包含本次提交，跳过重复上传"
	if tag != "" {
		ref, code, message = "refs/tags/"+tag, "push_tag_failed", "版本 Tag 同步尚未确认，产物已保存"
		skip = "版本 " + tag + " 已上传且内容一致，跳过重复上传"
	}
	if len(pending) == 0 {
		e.service.log(run.ID, "event", skip)
		return true
	}
	if len(pending) == len(urls) {
		pending = []string{run.RemoteName}
	}
	ctx, cancel := commandContext(e.ctx, releasePushTimeout)
	defer cancel()
	for _, destination := range pending {
		out, err := e.service.git(ctx, run.RepoRoot, "push", destination, ref)
		if err != nil {
			if !e.retry || !e.plan.hasDelivery() {
				message = uploadFailureMessage(out, err)
			}
			e.fail(e.stage, code, message)
			return false
		}
	}
	return true
}

func (e *releaseExecution) push(states []retryRemoteState) bool {
	if !e.retry && e.plan.Sync != nil {
		if err := e.service.verifyReleaseSync(e.ctx, e.run, e.plan.Sync); err != nil {
			e.failWith("pushing_branch", "remote_check_failed", err)
			return false
		}
	}
	if !e.step("pushing_branch") || !e.pushRef(states, "") {
		return false
	}
	if !e.run.CreateTag {
		return true
	}
	if !e.step("pushing_tag") {
		return false
	}
	for _, version := range releaseVersionsForRun(e.run, e.plan) {
		if err := e.service.ensureFrozenTag(e.ctx, e.run, e.plan, version, true); err != nil {
			e.failWith("pushing_tag", "tag_failed", err)
			return false
		}
		if !e.pushRef(states, version.TagName) {
			return false
		}
	}
	return true
}

func completionMessage(run *store.ReleaseRun, plan *executionPlan) string {
	if automationHandoffApplies(run, plan) {
		return "已交给 GitHub " + automationAction(plan) + "：" + strings.Join(releaseTagNames(releaseVersionsForRun(run, plan)), "、")
	} else if run.CreateTag && run.PushRemote {
		return "代码与 Tag 已推送：" + strings.Join(releaseTagNames(releaseVersionsForRun(run, plan)), "、")
	} else if !run.CreateTag && run.PushRemote {
		return "代码提交与推送完成（未创建 Tag）"
	} else if run.CreateTag {
		return "本地提交与 Tag 创建完成（未上传远程仓库）"
	} else {
		return "本地代码提交完成（未上传远程仓库）"
	}
}

func (e *releaseExecution) complete() {
	s, run := e.service, e.run
	if e.plan.hasDelivery() {
		if !e.step("delivery_publish") {
			return
		}
		if err := s.publishDeliveries(e.ctx, run); err != nil {
			e.failWith("delivery_publish", "", err)
			return
		}
	}
	if err := s.store.CompleteRelease(run.ID, run.CommitSHA, redact(completionMessage(run, e.plan))); err != nil {
		e.fail(e.stage, "release_state_failed", "发布操作已执行，但无法保存最终状态，请先核对发布结果")
		return
	}
	e.finishStage("", "")
	event := diagnostics.Event{
		Kind: "release", Severity: "info", Source: "release", Operation: "release.run",
		Stage: "completed", Status: "succeeded", DurationMS: time.Since(e.started).Milliseconds(),
		Message: "发布流程完成", Context: map[string]any{
			"commitSha": run.CommitSHA, "tagName": run.TagName, "targetVersion": run.TargetVersion,
			"createTag": run.CreateTag, "pushRemote": run.PushRemote,
		},
	}
	if e.retry {
		event.Operation, event.Message = "release.retry", "发布重试完成"
		event.Context = map[string]any{"commitSha": run.CommitSHA, "originalStage": run.Stage}
	}
	s.recordRelease(run, event)
}
