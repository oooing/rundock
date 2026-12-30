package publisher

import (
	"context"
	"github.com/launcher-sidecar/internal/diagnostics"
	"github.com/launcher-sidecar/internal/releaseconfig"
	"github.com/launcher-sidecar/internal/store"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

func (s *Service) worktreeSnapshot(ctx context.Context, repo string) (worktreeSnapshot, error) {
	raw, err := s.gitRaw(ctx, repo, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	changes := parseChanges(raw)
	hashes, err := fileHashesContext(ctx, repo, changes, nil)
	if err != nil {
		return nil, err
	}
	out := make(worktreeSnapshot, len(changes))
	for _, change := range changes {
		path := filepath.ToSlash(change.Path)
		out[path] = worktreeEntry{Status: change.Status, Tracked: change.Tracked, Hash: hashes[path]}
	}
	return out, nil
}

func verifyBuildSideEffects(before, after worktreeSnapshot, allowedPatterns []string) (bool, []string) {
	keys := map[string]bool{}
	for path := range before {
		keys[path] = true
	}
	for path := range after {
		keys[path] = true
	}
	allowed := compileArtifacts(allowedPatterns)
	unsafe := []string{}
	for path := range keys {
		oldEntry, oldOK := before[path]
		newEntry, newOK := after[path]
		if oldOK == newOK && oldEntry == newEntry {
			continue
		}
		tracked := (oldOK && oldEntry.Tracked) || (newOK && newEntry.Tracked)
		if !tracked && allowed.matches(path) {
			continue
		}
		unsafe = append(unsafe, path)
	}
	sort.Strings(unsafe)
	return len(unsafe) == 0, unsafe
}

func worktreeChangedMessage(paths []string) string {
	return "发现源码有变动，发布已停止。请返回检查，重新核对文件后再生成。\n变动文件：" + strings.Join(paths, "、")
}

func (s *Service) executeTargetChecks(ctx context.Context, run *store.ReleaseRun, plan *executionPlan) error {
	if plan.SkipChecks {
		return nil
	}
	if plan.CandidateID != "" {
		for _, target := range plan.Targets {
			if target.Steps.Check != "" {
				cand := s.lookupCandidate(plan.CandidateID)
				passed := false
				if cand != nil {
					cand.mu.Lock()
					for _, check := range cand.View.CheckResults {
						if check.ID == "target:"+target.ID && check.Status == CheckPassed {
							passed = true
						}
					}
					cand.mu.Unlock()
				}
				if !passed {
					return &targetExecutionError{Stage: "target_check", Code: "checks_unverified", Message: target.Name + " 的目标检查尚未在候选中通过"}
				}
				if err := s.store.MarkReleaseTargetStepDone(run.ID, target.ID, "check"); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return s.executeTargetPhaseInternal(ctx, run, plan, false, true)
}

func (s *Service) executeTargetPhase(ctx context.Context, run *store.ReleaseRun, plan *executionPlan, postPush bool) error {
	return s.executeTargetPhaseInternal(ctx, run, plan, postPush, false)
}

// A cloud-only handoff consumes the frozen ref and survives a sidecar restart.
func (p *executionPlan) needsCandidate(postPush bool) bool {
	return len(p.Targets) > 0 && p.CandidateID != "" && !(postPush && p.cloudOnly())
}

func (s *Service) targetCandidate(ctx context.Context, plan *executionPlan, postPush bool) (*releaseCandidate, *Error) {
	if !plan.needsCandidate(postPush) {
		return nil, nil
	}
	candidate := s.lookupCandidate(plan.CandidateID)
	if candidate == nil {
		return nil, &Error{Code: "candidate_not_found", Message: "隔离候选已失效，请重新检查后开始新发布"}
	}
	if err := validateCandidateBytes(ctx, candidate); err != nil {
		return nil, &Error{Code: "candidate_stale", Message: err.Error()}
	}
	return candidate, nil
}

func (s *Service) executeTargetPhaseInternal(ctx context.Context, run *store.ReleaseRun, plan *executionPlan, postPush, checksOnly bool) error {
	if len(plan.Targets) == 0 {
		return nil
	}
	if postPush && s.sealedDeliveryReady(run, plan) {
		return nil
	}
	executionRoot := run.RepoRoot
	candidate, problem := s.targetCandidate(ctx, plan, postPush)
	if problem != nil {
		return &targetExecutionError{Stage: "target_build", Code: problem.Code, Message: problem.Message}
	}
	if candidate != nil {
		executionRoot = candidate.Work
	}
	headStage := "target_build"
	if checksOnly {
		headStage = "target_check"
	} else if postPush {
		headStage = "target_publish"
	}
	if run.CommitSHA != "" {
		if err := s.ensureFrozenCommit(ctx, run); err != nil {
			return &targetExecutionError{Stage: headStage, Code: "release_commit_changed", Message: err.Error()}
		}
	}
	runs, err := s.store.ReleaseTargetRuns(run.ID)
	if err != nil {
		return err
	}
	state := map[string]*store.ReleaseTargetRun{}
	for _, targetRun := range runs {
		state[targetRun.TargetID] = targetRun
	}
	baseline, err := s.worktreeSnapshot(ctx, run.RepoRoot)
	if err != nil {
		return &targetExecutionError{Stage: "target_check", Code: "git_status_failed", Message: "无法检查构建前的工作区状态"}
	}
	for _, target := range plan.Targets {
		artifactRun := plan.targetRun(run, target)
		artifactRun.RepoRoot = executionRoot
		targetRun := state[target.ID]
		if postPush && target.Delivery != nil && target.Selection.Publish {
			continue
		}
		if targetRun == nil {
			return &targetExecutionError{Stage: "target_check", Code: "target_state_missing", Message: "发布目标状态不存在：" + target.ID, TargetID: target.ID}
		}
		if strings.EqualFold(strings.TrimSpace(target.Runner.Type), releaseconfig.RunnerGitPush) {
			if checksOnly {
				continue
			}
			if !postPush {
				if err := s.store.UpdateReleaseTargetRun(run.ID, target.ID, "waiting", "waiting_publish", "", "", true, false); err != nil {
					return err
				}
				continue
			}
			if err := s.store.UpdateReleaseRun(run.ID, "running", "target_publish", run.CommitSHA, "", "", false); err != nil {
				return err
			}
			if strings.HasPrefix(target.Steps.Publish, "workflow-dispatch:") {
				if err := s.dispatchCloudTarget(ctx, run, plan, target, targetRun); err != nil {
					code := "cloud_dispatch_unconfirmed"
					if dispatchErr, ok := err.(*Error); ok {
						code = dispatchErr.Code
					}
					return &targetExecutionError{Stage: "target_publish", Code: code, Message: err.Error(), TargetID: target.ID}
				}
			}
			s.log(run.ID, "event", target.Name+"：代码已推送；云端执行结果尚未确认")
			if err := s.store.MarkReleaseTargetStepDone(run.ID, target.ID, "publish"); err != nil {
				return err
			}
			targetRun.PublishDone = true
			if err := s.store.UpdateReleaseTargetRun(run.ID, target.ID, "handed_off", "cloud_pending", "", "", true, true); err != nil {
				return err
			}
			continue
		}
		workingDir, err := secureProjectPath(executionRoot, target.WorkingDir, true)
		if err != nil {
			_ = s.store.UpdateReleaseTargetRun(run.ID, target.ID, "failed", "checking", "target_working_dir_invalid", err.Error(), true, true)
			return &targetExecutionError{Stage: "target_check", Code: "target_working_dir_invalid", Message: err.Error(), TargetID: target.ID}
		}
		steps := targetStepsForPhase(target, targetRun, postPush, checksOnly)
		for _, step := range steps {
			stage := "target_" + step.name
			if postPush && (step.name == "publish" || step.name == "deploy") {
				if err := s.verifyFrozenTargetArtifacts(ctx, &artifactRun, target); err != nil {
					message := target.Name + " 的构建产物已变化：" + err.Error()
					_ = s.store.UpdateReleaseTargetRun(run.ID, target.ID, "failed", step.name, "artifact_changed", message, true, true)
					return &targetExecutionError{Stage: stage, Code: "artifact_changed", Message: message, TargetID: target.ID}
				}
			}
			if err := s.store.UpdateReleaseRun(run.ID, "running", stage, run.CommitSHA, "", "", false); err != nil {
				return err
			}
			if err := s.store.UpdateReleaseTargetRun(run.ID, target.ID, "running", step.name, "", "", true, false); err != nil {
				return err
			}
			s.log(run.ID, "event", target.Name+"："+stageText(stage))
			command := expandTargetCommand(step.command, run, plan, target)
			stepStarted := time.Now()
			stepCtx, cancel := commandContext(ctx, stepTimeout(target, step.name))
			out, commandErr := runTargetCommand(stepCtx, s.targetRunner, workingDir, command)
			cancel()
			stepStatus, stepSeverity, stepCode, stepMessage, stepKind := "succeeded", "info", "", target.Name+" 的命令执行完成", "performance"
			if commandErr != nil {
				stepStatus, stepSeverity, stepKind = "failed", "error", "error"
				stepCode, stepMessage = targetCommandFailure(target.Name, step.name, out, commandErr)
			}
			s.recordRelease(run, diagnostics.Event{
				Kind: stepKind, Severity: stepSeverity, Source: "release", Operation: "release.target_step",
				Stage: stage, Status: stepStatus, DurationMS: time.Since(stepStarted).Milliseconds(),
				ErrorCode: stepCode, Message: stepMessage,
				Context: map[string]any{"targetId": target.ID, "targetName": target.Name, "step": step.name},
			})
			if strings.TrimSpace(out) != "" {
				s.log(run.ID, "stdout", target.Name+"\n"+truncateTargetOutput(out))
			}
			failStep := func(code, message string) error {
				_ = s.store.UpdateReleaseTargetRun(run.ID, target.ID, "failed", step.name, code, message, true, true)
				return &targetExecutionError{Stage: stage, Code: code, Message: message, TargetID: target.ID}
			}
			stopForSourceChange := func(code, message string) error {
				if commandErr != nil {
					message += "\n" + stepMessage
				}
				return failStep(code, message)
			}
			if candidate != nil {
				if err := validateCandidateBytes(ctx, candidate); err != nil {
					return stopForSourceChange("build_changed_tree", "生成使用的源码副本有变动，发布已停止。请返回检查，重新核对文件后再生成。")
				}
			}
			if run.CommitSHA != "" {
				if err := s.ensureFrozenCommit(ctx, run); err != nil {
					return stopForSourceChange("release_commit_changed", "发布所用的 Git 提交已变化，已停止发布")
				}
			}
			after, err := s.worktreeSnapshot(ctx, run.RepoRoot)
			if err != nil {
				return stopForSourceChange("git_status_failed", "无法确认命令执行后的工作区状态")
			}
			var allowed []string
			if candidate == nil {
				allowed = expandedArtifactPatterns(run, plan, target)
			}
			if ok, changed := verifyBuildSideEffects(baseline, after, allowed); !ok {
				return stopForSourceChange("build_changed_tree", worktreeChangedMessage(changed))
			}
			baseline = after
			if commandErr != nil {
				return failStep(stepCode, stepMessage)
			}
			if err := s.store.MarkReleaseTargetStepDone(run.ID, target.ID, step.name); err != nil {
				return err
			}
			markTargetStepDone(targetRun, step.name)
		}
		if checksOnly {
			if err := s.store.UpdateReleaseTargetRun(run.ID, target.ID, "waiting", "checked", "", "", true, false); err != nil {
				return err
			}
			continue
		}
		if !postPush {
			if err := s.captureTargetArtifacts(ctx, &artifactRun, target, workingDir); err != nil {
				_ = s.store.UpdateReleaseTargetRun(run.ID, target.ID, "failed", "artifacts", "artifact_scan_failed", err.Error(), true, true)
				artifactStage := "target_build"
				if target.Selection.Package {
					artifactStage = "target_package"
				}
				return &targetExecutionError{Stage: artifactStage, Code: "artifact_scan_failed", Message: err.Error(), TargetID: target.ID}
			}
			if target.Selection.Publish || target.Selection.Deploy {
				if err := s.store.UpdateReleaseTargetRun(run.ID, target.ID, "waiting", "waiting_publish", "", "", true, false); err != nil {
					return err
				}
				continue
			}
		}
		if err := s.store.UpdateReleaseTargetRun(run.ID, target.ID, "succeeded", "completed", "", "", true, true); err != nil {
			return err
		}
	}
	return nil
}

type targetStep struct {
	name    string
	command string
}

func targetStepsForPhase(target planTarget, state *store.ReleaseTargetRun, postPush, checksOnly bool) []targetStep {
	steps := []targetStep{}
	if !postPush || checksOnly {
		if target.Steps.Check != "" && !state.CheckDone {
			steps = append(steps, targetStep{"check", target.Steps.Check})
		}
		if checksOnly {
			return steps
		}
		if target.Selection.Build && !state.BuildDone {
			steps = append(steps, targetStep{"build", target.Steps.Build})
		}
		if target.Selection.Package && !state.PackageDone {
			steps = append(steps, targetStep{"package", target.Steps.Package})
		}
	} else {
		if target.Selection.Publish && !state.PublishDone {
			steps = append(steps, targetStep{"publish", target.Steps.Publish})
		}
		if target.Selection.Deploy && !state.DeployDone {
			steps = append(steps, targetStep{"deploy", target.Steps.Deploy})
		}
	}
	return steps
}

func markTargetStepDone(state *store.ReleaseTargetRun, step string) {
	switch step {
	case "check":
		state.CheckDone = true
	case "build":
		state.BuildDone = true
	case "package":
		state.PackageDone = true
	case "publish":
		state.PublishDone = true
	case "deploy":
		state.DeployDone = true
	}
}

func expandTargetCommand(command string, run *store.ReleaseRun, plan *executionPlan, target planTarget) string {
	forTarget := plan.targetRun(run, target)
	return expandTargetValues(&forTarget, target, command)
}

// Always start from the original run. An unversioned target must never inherit
// another target's tag or version from a previous iteration.
func (plan *executionPlan) targetRun(run *store.ReleaseRun, target planTarget) store.ReleaseRun {
	bound := *run
	if selected, ok := plan.releaseVersionForGroup(target.VersionGroup); ok {
		bound.TargetVersion, bound.TagName = selected.TargetVersion, selected.TagName
	}
	return bound
}

func (s *Service) verifyArtifactCommand(ctx context.Context, run *store.ReleaseRun, target planTarget, working string, check releaseconfig.Verification) error {
	s.log(run.ID, "event", target.Name+"：验证 "+check.Name)
	seconds := check.TimeoutSeconds
	if seconds == 0 {
		seconds = 600
	}
	verifyCtx, cancel := commandContext(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	out, err := runTargetCommand(verifyCtx, s.targetRunner, working, expandTargetValues(run, target, check.Command))
	if strings.TrimSpace(out) != "" {
		s.log(run.ID, "stdout", target.Name+"\n"+truncateTargetOutput(redactSensitiveLog(out)))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return &Error{Code: "artifact_verification_failed", Message: target.Name + " 的产物验证失败：" + check.Name}
	}
	return nil
}

func (target planTarget) artifactPatterns() []string {
	patterns := append([]string{}, target.Artifacts...)
	for _, rule := range target.ArtifactRules {
		patterns = append(patterns, rule.Pattern)
	}
	return patterns
}

func expandedArtifactPatterns(run *store.ReleaseRun, plan *executionPlan, target planTarget) []string {
	patterns := target.artifactPatterns()
	for i, pattern := range patterns {
		pattern = filepath.ToSlash(filepath.Clean(filepath.FromSlash(pattern)))
		if target.WorkingDir != "" && target.WorkingDir != "." {
			pattern = strings.TrimSuffix(filepath.ToSlash(target.WorkingDir), "/") + "/" + pattern
		}
		patterns[i] = expandTargetCommand(pattern, run, plan, target)
	}
	return patterns
}

type artifactPatterns []*regexp.Regexp

func compileArtifacts(patterns []string) artifactPatterns {
	compiled := make(artifactPatterns, len(patterns))
	for i, p := range patterns {
		compiled[i] = globPattern(p)
	}
	return compiled
}

func (compiled artifactPatterns) matches(path string) bool {
	path = filepath.ToSlash(path)
	for _, re := range compiled {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

func globPattern(pattern string) *regexp.Regexp {
	chars := []rune(filepath.ToSlash(pattern))
	var out strings.Builder
	out.WriteByte('^')
	for i := 0; i < len(chars); i++ {
		switch chars[i] {
		case '*':
			if i+1 < len(chars) && chars[i+1] == '*' {
				out.WriteString(".*")
				i++
			} else {
				out.WriteString("[^/]*")
			}
		case '?':
			out.WriteString("[^/]")
		default:
			out.WriteString(regexp.QuoteMeta(string(chars[i])))
		}
	}
	out.WriteByte('$')
	return regexp.MustCompile(out.String())
}
