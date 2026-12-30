package launcher

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/diagnostics"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/store"
)

// recheckAndAggregate 持续复查 service，并按已确认的健康状态综合项目状态。
func (l *Launcher) recheckAndAggregate(appID string, rt *app.Runtime, col *logbus.Collector, checks map[string]*serviceHealthCheck, checkedAt time.Time, readiness *startupReadiness) {
	if cur := rt.GetStatus(); cur == app.StatusStopped || cur == app.StatusFailed || cur == app.StatusStopping {
		return
	}
	l.Manager.RetryPendingStatus(rt)
	svcs, err := l.Store.ListServicesByRun(rt.RunID)
	if err != nil {
		log.Printf("[health] read services for run %s: %v", rt.RunID, err)
		return
	}
	changed := len(svcs) != len(checks)
	incomplete := false
	now := checkedAt.UTC().Format(time.RFC3339)
	healthy, unhealthy := 0, 0
	active := map[string]bool{}
	for _, svc := range svcs {
		active[svc.ID] = true
	}
	for id := range checks {
		if !active[id] {
			delete(checks, id)
			changed = true
		}
	}
	for _, svc := range svcs {
		scope := svc.StatusScope
		if scope == "" || (readiness != nil && len(readiness.urls) > 0) {
			scope = serviceStatusScope(readiness, svc.Port)
		}
		if svc.StatusScope != scope {
			if err := l.Store.UpdateServiceStatusScope(svc.ID, scope); err != nil {
				log.Printf("[health] save scope for service %s: %v", svc.ID, err)
				incomplete = true
				continue
			}
			svc.StatusScope = scope
			changed = true
		}
		required := scope == "required"
		check := checks[svc.ID]
		if check == nil {
			changed = true
			check = &serviceHealthCheck{}
			checks[svc.ID] = check
		} else if check.nextCheck.IsZero() {
			// Republish the full snapshot withheld during an interrupted write.
			changed = true
		}
		listenerFailure := readiness.listenerFailure(svc.Port)
		if listenerFailure == "owner_unverified" {
			// No fresh evidence. Do not claim a service failed or probe an unknown owner.
			return
		}
		if checkedAt.Before(check.nextCheck) && listenerFailure == "" && !check.lostListener {
			if !required {
				continue
			}
			switch svc.Health {
			case "healthy":
				healthy++
			case "unhealthy":
				unhealthy++
			}
			continue
		}
		check.lostListener = listenerFailure != ""
		prev := svc.Health
		probeStarted := time.Now()
		var hr *probe.HealthResult
		if listenerFailure != "" {
			hr = &probe.HealthResult{URL: svc.URL, Error: listenerFailure}
		} else if readiness != nil && readiness.urls[svc.Port] != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			hr = probe.CheckURL(ctx, readiness.urls[svc.Port])
			cancel()
		} else {
			hr = l.probeService(svc.URL)
		}
		probeDuration := time.Since(probeStarted)
		// 停止期间返回的探测结果不能再改写服务健康状态。
		if cur := rt.GetStatus(); cur == app.StatusStopped || cur == app.StatusFailed || cur == app.StatusStopping {
			return
		}
		ok := hr != nil && hr.Reachable
		probeURL := svc.URL
		if hr != nil {
			probeURL = hr.URL
		}
		if l.Diagnostics != nil && (probeDuration >= 500*time.Millisecond || !ok) {
			status := "reachable"
			severity := "info"
			if !ok {
				status = "unreachable"
				severity = "warn"
			}
			l.Diagnostics.Record(diagnostics.Event{
				AppID: appID, RunID: rt.RunID, Kind: "performance", Severity: severity, Source: "health",
				Operation: "health.probe", Status: status, DurationMS: probeDuration.Milliseconds(),
				Message: "服务健康检查完成", Context: map[string]any{"port": svc.Port, "role": svc.Role},
			})
		}
		health, reason := "healthy", ""
		if !ok {
			if check.failures < startupFailureThreshold {
				check.failures++
			}
			if prev == "healthy" && check.failures < healthFailureThreshold && listenerFailure != "owner_changed" {
				// A single failed probe does not flip a known healthy service.
				reason = listenerFailure
			} else {
				health, reason = "unhealthy", healthFailureReason(hr)
			}
		} else {
			check.failures = 0
		}
		// Subscribers re-read SQLite. Don't publish state they can't read, or
		// let the success interval skip the next probe after a failed write.
		if err := l.Store.UpdateServiceProbe(svc.ID, health, now, reason, probeURL); err != nil {
			log.Printf("[health] save probe for service %s: %v", svc.ID, err)
			check.nextCheck = time.Time{}
			incomplete = incomplete || required
			continue
		}
		changed = changed || prev != health || svc.HealthReason != reason || svc.HealthProbeURL != probeURL
		svc.Health, svc.HealthReason = health, reason
		svc.LastChecked, svc.HealthProbeURL = now, probeURL
		if required {
			if health == "healthy" {
				healthy++
			} else {
				unhealthy++
			}
		}
		if ok {
			check.nextCheck = checkedAt.Add(probeDuration).Add(healthyCheckInterval)
			if col != nil && prev != "healthy" {
				detail := ""
				if hr != nil {
					detail = fmt.Sprintf(" status=%d server=%q title=%q", hr.StatusCode, hr.Server, hr.Title)
				}
				col.Info(fmt.Sprintf("[健康] %s port=%d %s → healthy%s", svc.URL, svc.Port, prev, detail))
			}
			// 顺带：用响应头升级 auto 服务角色（仅当前还是 unknown 时，避免覆盖已有判定）。
			if svc.RoleSource == store.RoleSourceAuto && svc.Role == store.RoleUnknown && prev != "unknown" {
				go l.refineRoleWithProbe(rt, svc.ID, svc.Port, svc.URL)
			}
		} else {
			check.nextCheck = checkedAt.Add(probeDuration).Add(healthRetryInterval)
			if col != nil && health == "healthy" {
				col.Warn(fmt.Sprintf("[健康] %s port=%d 首次失败，等待复查确认", svc.URL, svc.Port))
			} else if col != nil && prev != "unhealthy" {
				col.Warn(fmt.Sprintf("[健康] %s port=%d %s → unhealthy（原因=%s scope=%s probe=%s）", svc.URL, svc.Port, prev, reason, scope, probeURL))
			}
		}
	}

	// 木桶原则综合项目状态
	cur := rt.GetStatus()
	if cur == app.StatusStopped || cur == app.StatusFailed || cur == app.StatusStopping {
		return
	}
	if incomplete {
		if cur == app.StatusRunning {
			l.Manager.Transition(rt, app.StatusDegraded, nil)
		}
		return
	}
	// Probe timestamps alone do not invalidate the dashboard.
	if l.Hub != nil && changed {
		l.Hub.BroadcastServices(appID, rt.RunID, svcs)
	}
	if l.waitForReadiness(rt, readiness, svcs, checks, col) {
		return
	}
	switch {
	case unhealthy > 0:
		// 任一不健康 => degraded
		if cur != app.StatusDegraded {
			if col != nil {
				col.Warn(fmt.Sprintf("[状态] %s → degraded（healthy=%d unhealthy=%d）", cur, healthy, unhealthy))
			}
			l.Manager.Transition(rt, app.StatusDegraded, nil)
		}
	case healthy > 0 && unhealthy == 0:
		// 全部健康 => running
		if cur != app.StatusRunning {
			if col != nil {
				col.Info(fmt.Sprintf("[状态] %s → running（全部 %d 个服务健康）", cur, healthy))
			}
			l.Manager.Transition(rt, app.StatusRunning, nil)
		}
	default:
		// 全 unknown（刚发现还没探）：保持 starting
		if col != nil && cur == app.StatusStarting {
			col.Debug(fmt.Sprintf("[状态] 保持 starting（services=%d healthy=%d unhealthy=%d）", len(svcs), healthy, unhealthy))
		}
	}
}

func healthFailureReason(hr *probe.HealthResult) string {
	if hr == nil {
		return "connection_failed"
	}
	if hr.Error != "" {
		return hr.Error
	}
	if hr.StatusCode > 0 {
		return fmt.Sprintf("http_status:%d", hr.StatusCode)
	}
	return "connection_failed"
}

// probeService 单次健康检查某 URL，返回含响应头/Title 的结果（供角色识别复用）。
// 返回 nil 表示 URL 为空；不可达时返回的 HealthResult.Reachable=false。
func (l *Launcher) probeService(url string) *probe.HealthResult {
	if url == "" {
		return nil
	}
	cctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return probe.CheckHealth(cctx, url)
}

func (l *Launcher) probeRole(url string) *probe.HealthResult {
	if url == "" {
		return nil
	}
	cctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return probe.CheckRole(cctx, url)
}

// ClassifyService shares the same signal precedence for discovery and manual
// re-identification. The supplied response must come from the service itself.
func (l *Launcher) ClassifyService(runID string, port int, declared probe.Role, response *probe.HealthResult) (probe.Role, probe.Confidence) {
	input := probe.ClassifyInput{Port: port, DeclaredRole: declared}
	logs, _ := l.Store.SearchLogs(runID, strconv.Itoa(port), 20)
	for _, entry := range logs {
		input.LogHints = append(input.LogHints, entry.Text)
	}
	return probe.Classify(input.WithHTTP(response))
}

// refineRoleWithProbe 异步用 HTTP 响应头/Title 重新 classify，仅在 role_source=auto 时升级。
// runID 用于升级成功后广播刷新前端。
func (l *Launcher) refineRoleWithProbe(rt *app.Runtime, serviceID string, port int, url string) {
	if rt.ProcessHandle != nil && !l.OwnsListener(rt, port) {
		return
	}
	appID, runID := rt.AppID, rt.RunID
	hr := l.probeRole(url)
	if hr == nil {
		return
	}
	role, conf := probe.Classify(probe.ClassifyInput{}.WithHTTP(hr))
	// 仅中置信度(响应头/title/CT)以上才升级；低置信度(日志)不值得覆盖。
	if conf < probe.ConfMedium {
		return
	}
	if updated, err := l.Store.UpdateServiceRoleIfAuto(serviceID, string(role)); err != nil || !updated {
		return // 未实际更新(行已删/已锁定/值未变):不广播,避免 ghost broadcast
	}
	// 广播刷新前端（复用 app:services）。
	if l.Hub != nil {
		if svcs, err := l.Store.ListServicesByRun(runID); err == nil {
			l.Hub.BroadcastServices(appID, runID, svcs)
		}
	}
}
