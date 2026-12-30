package publisher

import (
	"context"
	"strings"
)

// Recover only abandons rows whose repository OS lock can be acquired. Another
// sidecar sharing the data directory may still own a queued/running operation.
func (s *Service) RecoverReleases() error {
	ids, err := s.store.UnfinishedReleaseIDs()
	if err != nil {
		return err
	}
	localIDs, err := s.store.LocalBuildRecoveryIDs()
	if err != nil {
		return err
	}
	ids = append(ids, localIDs...)
	for _, id := range ids {
		run, err := s.store.GetReleaseRun(id)
		if err != nil {
			return err
		}
		if run == nil || !s.reserve(run.RepoRoot) {
			continue
		}
		err = s.recoverReservedRelease(id, run.RepoRoot)
		s.release(run.RepoRoot)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) recoverReservedRelease(id, repo string) error {
	run, err := s.store.GetReleaseRun(id)
	if err != nil || run == nil || run.RepoRoot != repo {
		return err
	}
	if IsLocalBuild(run) {
		return s.recoverLocalBuild(run)
	}
	if run.Status != "running" && run.Status != "queued" {
		return nil
	}
	// Only local manifests. Recovery must never run commands or publish.
	s.recoverFormalLocalArtifacts(run)
	return s.store.UpdateReleaseRun(id, "failed", run.Stage, run.CommitSHA, "release_interrupted", "执行进程已结束；继续操作将先核对保存的产物和远端结果", true)
}

func (s *Service) runContext(runID string) (context.Context, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	if s.runCancels == nil {
		s.runCancels = map[string]context.CancelFunc{}
	}
	s.runCancels[runID] = cancel
	return ctx, func() {
		cancel()
		s.mu.Lock()
		delete(s.runCancels, runID)
		s.mu.Unlock()
	}
}

func (s *Service) Cancel(runID string) error {
	// Capture this attempt only. Never carry a late cancellation into a retry.
	s.mu.Lock()
	cancel := s.runCancels[runID]
	s.mu.Unlock()
	run, err := s.store.GetReleaseRun(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return &Error{Code: "release_not_found", Message: "发布任务不存在"}
	}
	if run.Status != "running" && run.Status != "queued" {
		return nil
	}
	if cancel == nil {
		return &Error{Code: "release_in_progress", Message: "该任务由其他实例执行，请在启动它的窗口取消"}
	}
	if IsLocalBuild(run) {
		s.log(runID, "event", "正在取消本地构建；已验证保存的产物会保留")
	} else {
		s.log(runID, "event", "正在取消；已保存产物和远端草稿将保留")
	}
	cancel()
	return nil
}

func deliveryStage(stage string) bool { return strings.HasPrefix(stage, "delivery_") }
