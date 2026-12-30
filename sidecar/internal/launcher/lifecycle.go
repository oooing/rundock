package launcher

import (
	"context"
	"fmt"
	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/diagnostics"
	"time"
)

// watchExit 等进程退出，更新状态。
func (l *Launcher) watchExit(rt *app.Runtime, rs *runState) {
	appID, col := rt.AppID, rs.collector
	exitCode, waitErr := rs.handle.Wait()
	rs.cancel()
	if err := rs.handle.Close(); err != nil && col != nil {
		col.Warn(fmt.Sprintf("[退出] 关闭进程资源时出错，末尾日志可能不完整: %v", err))
	}

	cur := rt.GetStatus()
	if col != nil {
		defer col.Finish()
		if waitErr != nil {
			col.Warn(fmt.Sprintf("[退出] Wait 返回错误: %v（exitCode=%d prevStatus=%s）", waitErr, exitCode, cur))
		} else {
			col.Info(fmt.Sprintf("[退出] 进程结束 exitCode=%d prevStatus=%s", exitCode, cur))
		}
	}

	next := app.StatusStopped
	if exitCode != 0 || waitErr != nil {
		next = app.StatusFailed
	}
	// When a stop wins the state transition it must verify all tracked
	// children before removing this run. A late watcher cannot finish it.
	if !l.Manager.Transition(rt, next, &exitCode) {
		return
	}
	l.removeRun(rt)
	if next == app.StatusFailed && col != nil {
		col.Error(fmt.Sprintf("[状态] %s → failed（退出码 %d）", cur, exitCode))
	}
	if l.Diagnostics != nil {
		severity := "info"
		errorCode := ""
		if next == app.StatusFailed {
			severity = "error"
			errorCode = "process_exit_nonzero"
		}
		context := map[string]any{"exitCode": exitCode, "previousStatus": cur}
		if waitErr != nil {
			context["waitError"] = waitErr.Error()
		}
		l.Diagnostics.Record(diagnostics.Event{
			AppID: appID, RunID: rt.RunID, Kind: "lifecycle", Severity: severity, Source: "process",
			Operation: "app.run", Status: next, DurationMS: time.Since(rt.StartedAt).Milliseconds(),
			ErrorCode: errorCode, Message: "项目进程已退出",
			Context: context,
		})
	}
	if col != nil && next == app.StatusStopped {
		col.Info(fmt.Sprintf("[状态] %s → stopped", cur))
	}
}

// Stop 先请求正常退出，等待宽限期，再按本轮进程组清理并核实退出。
func (l *Launcher) Stop(appID string) (err error) {
	return l.stop(appID, true, false)
}

// StopForUpdate never escalates to killing a live process after the grace period.
func (l *Launcher) StopForUpdate(appID string) error { return l.stop(appID, false, false) }

// StopForConfirmedUpdate is only for an explicitly confirmed activation. It may
// finish stopping a dedicated, owned process group after the grace period. Never
// fall back to killing a PID tree or a port owner for this operation.
func (l *Launcher) StopForConfirmedUpdate(appID string) error { return l.stop(appID, true, true) }

func (l *Launcher) stop(appID string, force, requireOwnedGroup bool) (err error) {
	started := time.Now()
	defer func() {
		if l.Diagnostics == nil {
			return
		}
		status, severity, errorCode, message := "succeeded", "info", "", "项目停止操作完成"
		if err != nil {
			status, severity, errorCode, message = "failed", "error", "stop_failed", err.Error()
		}
		l.Diagnostics.Record(diagnostics.Event{
			AppID: appID, Kind: "performance", Severity: severity, Source: "launcher",
			Operation: "app.stop", Status: status, DurationMS: time.Since(started).Milliseconds(),
			ErrorCode: errorCode, Message: message,
		})
	}()
	l.mu.Lock()
	rs, ok := l.runs[appID]
	l.mu.Unlock()
	rt, _ := l.Manager.Registry.Get(appID)
	if !ok || rt == nil || rs.runID != rt.RunID || rs.handle == nil {
		if l.Manager.Registry.IsRunning(appID) || ok && rs.handle == nil {
			return fmt.Errorf("无法确认项目的托管进程组，未停止项目；请手动停止后重试")
		}
		return nil
	}
	gracePeriod := durationFromSetting(l.Store, "grace_period_seconds", 8)
	if (!force || requireOwnedGroup) && gracePeriod > 15*time.Second {
		gracePeriod = 15 * time.Second
	}
	col := rs.collector
	if !l.Manager.Transition(rt, app.StatusStopping, nil) {
		if rt.GetStatus() == app.StatusStopping {
			return fmt.Errorf("已有启停操作进行中，请稍后重试")
		}
		return nil
	}
	if col != nil {
		col.Info(fmt.Sprintf("[停止] 开始停止 pid=%d grace=%ds", rs.rootPID, int(gracePeriod/time.Second)))
	}

	// Remember only this run's process tree. Never kill a port's unrelated owner.
	owned, supported, queryErr := ownedRunProcesses(rt)
	if requireOwnedGroup && !supported && queryErr == nil {
		queryErr = fmt.Errorf("没有独立的托管进程组，请手动停止项目")
	}
	if queryErr != nil {
		l.Manager.FinishStop(rt, app.StatusDegraded, nil)
		return fmt.Errorf("无法确认本次启动的进程组，未按端口关闭任何程序：%w", queryErr)
	}
	l.mu.Lock()
	if rs.stopIdentities == nil {
		rs.stopIdentities = map[int]uint64{}
	}
	for pid, created := range owned {
		if _, ok := rs.stopIdentities[pid]; !ok {
			rs.stopIdentities[pid] = created
		}
	}
	tracked := map[int]uint64{}
	for pid, created := range rs.stopIdentities {
		tracked[pid] = created
	}
	l.mu.Unlock()

	finished := func() bool {
		select {
		case <-rs.exitDone:
		default:
			return false
		}
		for pid, created := range tracked {
			if pid != rs.rootPID && !processIdentityGone(pid, created) {
				return false
			}
		}
		return true
	}
	wait := func(duration time.Duration) bool {
		deadline := time.Now().Add(duration)
		for {
			if finished() {
				return true
			}
			if time.Now().After(deadline) {
				return false
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	finish := func() error {
		if col != nil {
			col.Info("[停止] 根进程及已跟踪子进程均已退出")
			col.Finish()
		}
		code := 0
		l.Manager.FinishStop(rt, app.StatusStopped, &code)
		l.removeRun(rt)
		return nil
	}
	if finished() {
		return finish()
	}
	if err := rs.handle.GracefulStop(); err != nil {
		if col != nil {
			col.Warn(fmt.Sprintf("[停止] 优雅停止信号发送失败: %v", err))
		}
	} else if col != nil {
		col.Debug("[停止] 已发送优雅停止信号（Ctrl+C）")
	}
	if wait(gracePeriod) {
		return finish()
	}

	if !force {
		l.Manager.FinishStop(rt, app.StatusDegraded, nil)
		return fmt.Errorf("项目未正常退出，已取消安装；请保存工作并手动停止后重试")
	}

	if col != nil {
		if requireOwnedGroup {
			col.Warn("[停止] 正常退出超时，按用户确认结束本次托管进程组；不会按端口关闭其他程序")
		} else {
			col.Warn("[停止] grace 超时，强制终止进程树")
		}
	}
	select {
	case <-rs.exitDone: // Root already reaped; do not taskkill a potentially reused PID.
	default:
		if err := rs.handle.Terminate(); err != nil && col != nil {
			col.Warn(fmt.Sprintf("[停止] 强制终止返回: %v", err))
		}
	}
	if wait(3 * time.Second) {
		return finish()
	}
	// Keep the run tracked and retryable. Never claim stopped while children live.
	l.Manager.FinishStop(rt, app.StatusDegraded, nil)
	return fmt.Errorf("停止未完成：仍有进程或资源未退出，请查看日志后重试")
}

func (l *Launcher) removeRun(rt *app.Runtime) {
	l.mu.Lock()
	if rs := l.runs[rt.AppID]; rs != nil && rs.runID == rt.RunID {
		delete(l.runs, rt.AppID)
	}
	l.mu.Unlock()
	l.Manager.Registry.RemoveCurrent(rt)
}

// StopAll 停止所有正在运行的 app（用于退出前清理）。并发停止，等待全部完成或超时。
// 返回成功停止的数量。
func (l *Launcher) StopAll() int {
	runnings := l.Manager.Registry.All()
	if len(runnings) == 0 {
		return 0
	}
	done := make(chan bool, len(runnings))
	for _, rt := range runnings {
		go func() { done <- l.Stop(rt.AppID) == nil }()
	}
	// 总超时：单个 Stop 最多 grace+几秒，这里给充裕上限
	deadline := time.NewTimer(durationFromSetting(l.Store, "grace_period_seconds", 8) + 5*time.Second)
	defer deadline.Stop()
	stopped := 0
	for i := 0; i < len(runnings); i++ {
		select {
		case r := <-done:
			if r {
				stopped++
			}
		case <-deadline.C:
			return stopped // 超时，返回已停止的数量
		}
	}
	return stopped
}

// Restart = Stop + Start。
func (l *Launcher) Restart(ctx context.Context, appID string) (err error) {
	started := time.Now()
	defer func() {
		if l.Diagnostics == nil {
			return
		}
		status, severity, errorCode, message := "succeeded", "info", "", "项目重启操作完成"
		if err != nil {
			status, severity, errorCode, message = "failed", "error", "restart_failed", err.Error()
		}
		l.Diagnostics.Record(diagnostics.Event{
			AppID: appID, Kind: "performance", Severity: severity, Source: "launcher",
			Operation: "app.restart", Status: status, DurationMS: time.Since(started).Milliseconds(),
			ErrorCode: errorCode, Message: message,
		})
	}()
	if l.Manager.Registry.IsRunning(appID) {
		if err := l.Stop(appID); err != nil {
			return err
		}
		// Stop already verified exit. Start checks fresh bindings and identity.
	}
	return l.Start(ctx, appID)
}
