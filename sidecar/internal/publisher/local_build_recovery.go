package publisher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/launcher-sidecar/internal/store"
)

// Called only while RecoverReleases owns the repository's process/OS lock.
// Recovery repairs metadata, never executes commands or upgrades run success.
func (s *Service) recoverLocalBuild(run *store.ReleaseRun) error {
	plan, planErr := parseLocalBuildPlan(run)
	if planErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if err := s.reconcileLocalBuildArtifacts(ctx, run, &plan.executionPlan); err != nil {
			s.log(run.ID, "error", "中断产物未恢复："+redact(err.Error()))
		}
		cancel()
		ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
		if err := cleanupRecordedLocalSnapshot(ctx, plan); err != nil {
			s.log(run.ID, "error", "临时源码未清理，已保留目录："+redact(err.Error()))
		}
		cancel()
	} else {
		s.log(run.ID, "error", "本地构建计划无效，未读取或清理磁盘目录")
	}
	if run.Status != "queued" && run.Status != "running" {
		return nil // A cancelled/failed operation keeps its original result.
	}
	return s.store.StopLocalBuild(run, "local_interrupted", "local_build_interrupted", "本地构建被中断；已保存产物仍可取回，需要继续构建时请重新开始")
}

// Formal tasks can also have completed local, undelivered outputs. Recover
// only saved bytes for unfinished tasks; their candidate, Git and remote state
// remain the responsibility of the existing explicit retry path.
func (s *Service) recoverFormalLocalArtifacts(run *store.ReleaseRun) {
	plan, err := parseExecutionPlan(run.ExecutionPlan)
	if err != nil {
		s.log(run.ID, "error", "发布计划无效，未核验中断的本地产物")
		return
	}
	if !plan.hasUndeliveredLocalArtifacts() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.reconcileLocalBuildArtifacts(ctx, run, plan); err != nil {
		s.log(run.ID, "error", "中断的本地产物未恢复："+redact(err.Error()))
	}
}

func (s *Service) reconcileLocalBuildArtifacts(ctx context.Context, run *store.ReleaseRun, plan *executionPlan) error {
	if _, _, err := s.localArtifactRun(run.ID); err != nil {
		return err
	}
	rows, err := s.store.LocalBuildArtifactManifests(run.ID)
	if err != nil {
		return err
	}
	registered := map[string]bool{}
	for _, row := range rows {
		registered[row.TargetID] = true
	}
	artifacts, err := s.store.ReleaseArtifacts(run.ID)
	if err != nil {
		return err
	}
	var problems []error
	for _, target := range plan.Targets {
		if registered[target.ID] || !undeliveredLocalTarget(target) {
			continue
		}
		dir, err := s.localArtifactTargetDirectory(run.ID, target.ID)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue // A directory alone never proves a complete, verified output.
		}
		if err := s.reconcileLocalArtifactTarget(ctx, run, plan, target, artifacts, dir); err != nil {
			problems = append(problems, fmt.Errorf("%s：%w", target.Name, err))
		}
	}
	return errors.Join(problems...)
}

func (s *Service) reconcileLocalArtifactTarget(ctx context.Context, run *store.ReleaseRun, plan *executionPlan, target planTarget, artifacts []*store.ReleaseArtifact, dir string) error {
	if !localArtifactTargetBelongs(plan, target.ID) || !undeliveredLocalTarget(target) {
		return errors.New("产物目标不属于本次未上传的本地构建")
	}
	if _, err := checkedLocalPath(s.store.ReleaseDataDir(), filepath.Join("local-builds", run.ID, target.ID), true); err != nil {
		return err
	}
	lease, err := lockLocalArtifactVault(s.store.ReleaseDataDir(), run.ID)
	if err != nil {
		return err
	}
	defer lease.release()
	if err := lease.holdTree(ctx, dir); err != nil {
		return err
	}
	targetRun := plan.targetRun(run, target)
	manifest, _, err := localArtifactPlan(&targetRun, target, artifacts)
	if err != nil {
		return err
	}
	expected, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	// The disk document supplies no authority: all fields and final file names
	// are reconstructed from the frozen target and captured DB metadata. Hold
	// those exact verified bytes and directories through the visibility commit,
	// just as normal saving does; recovery cannot reopen a check-to-commit race.
	if err := lease.verifyAndHoldManifest(dir, expected); err != nil {
		return fmt.Errorf("磁盘清单与数据库已捕获产物不一致或不可读取，未登记：%w", err)
	}
	if err := lease.verifyAndHoldFiles(ctx, dir, manifest); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.store.SealLocalBuildArtifacts(run.ID, target.ID, expected); err != nil {
		return err
	}
	s.log(run.ID, "event", target.Name+"：已核验并恢复保存的本地产物；任务仍为中断，未继续执行")
	return nil
}
