package launcher

import (
	"context"
	"fmt"
	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/store"
	"maps"
	"runtime"
	"sort"
	"strings"
	"time"
)

// RefreshStarting wakes only unresolved runs after new process evidence is
// available. Periodic ticks remain the fallback for slow builds and restarts.
func (l *Launcher) RefreshStarting() {
	for _, rt := range l.Manager.Registry.All() {
		if rt.GetStatus() != app.StatusStarting {
			continue
		}
		l.mu.Lock()
		rs := l.runs[rt.AppID]
		if rs != nil && rs.runID == rt.RunID {
			select {
			case rs.scan <- struct{}{}:
			default:
			}
		}
		l.mu.Unlock()
	}
}

// watchServices 多服务监测核心循环。
// 周期性扫描本进程树新增的所有监听端口，每个端口记为一个 service 并做健康检查。
// 项目状态按必要服务综合：显式 ready 声明以外的端口仅供辅助观察。
//
// 与旧逻辑区别：不再只盯第一个端口，而是发现全部端口，每个独立判定，综合出项目状态。
func (l *Launcher) watchServices(ctx context.Context, scan <-chan struct{}, appID string, rt *app.Runtime, before []probe.PortListener, manualRoles map[int]string, declaredRoles map[int]probe.Role, hintedPorts map[int]bool, col *logbus.Collector, readiness *startupReadiness) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	checks := map[string]*serviceHealthCheck{} // 仅由本次运行的监测循环使用
	scanRound := 0
	for port, url := range readiness.urls {
		hintedPorts[port] = true
		if col != nil {
			col.Info("[就绪] 必须就绪: " + url)
		}
	}

	if col != nil {
		col.Info("[监测] 开始服务发现 tick=3s")
		if len(declaredRoles) > 0 {
			parts := make([]string, 0, len(declaredRoles))
			for p, r := range declaredRoles {
				parts = append(parts, fmt.Sprintf("%d=%s", p, r))
			}
			sort.Strings(parts)
			col.Debug(fmt.Sprintf("[监测] 脚本声明角色: %s", strings.Join(parts, ", ")))
		}
		if len(hintedPorts) > 0 {
			col.Debug(fmt.Sprintf("[监测] portHints: %v", keysOfInt(hintedPorts)))
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-scan:
		case <-ticker.C:
		}
		cur := rt.GetStatus()
		if cur == app.StatusStopped || cur == app.StatusFailed {
			return
		}
		// An update may cancel a graceful stop. Pause probing while stopping,
		// but keep this run's monitor alive so degraded/running can recover.
		if cur == app.StatusStopping {
			continue
		}
		scanRound++
		// 扫描新增端口，登记为 service
		l.discoverServices(appID, rt, before, manualRoles, declaredRoles, hintedPorts, col, scanRound, readiness)
		// 对所有 service 做健康检查，并综合出项目状态
		l.recheckAndAggregate(appID, rt, col, checks, time.Now(), readiness)
	}
}

// discoverServices 发现属于本 App 的所有监听端口，每个登记为一个 service（去重）。
//
// Windows 原生托管以 Job 成员为准，入口退出不影响归属；日志 URL 不能扩大归属。
// 无原生进程组的平台保留进程树及日志 URL + 启动时间窗的旧回退行为。
func (l *Launcher) discoverServices(appID string, rt *app.Runtime, before []probe.PortListener, manualRoles map[int]string, declaredRoles map[int]probe.Role, hintedPorts map[int]bool, col *logbus.Collector, scanRound int, readiness *startupReadiness) {
	if readiness != nil {
		readiness.listeners = &runListeners{} // Unknown until both queries succeed.
	}
	all, snapshotErr := probe.SnapshotListenersChecked()
	if snapshotErr != nil {
		if runtime.GOOS == "windows" {
			if col != nil {
				col.Warn("[监测] 读取监听端口失败，等待下一次检查：" + snapshotErr.Error())
			}
			return
		}
		all = probe.SnapshotListeners()
	}

	// === 证据1：进程树归属 ===
	treePIDs, authoritative, err := ownedRunProcesses(rt)
	if err != nil {
		if col != nil {
			col.Warn("[监测] 无法读取本次启动的进程组，暂不登记新端口：" + err.Error())
		}
		return
	}
	if authoritative && l.FilterServiceProcesses != nil {
		treePIDs = l.FilterServiceProcesses(appID, treePIDs)
		if treePIDs == nil {
			// No current process snapshot. Keep the prior verified services
			// until we have evidence that they really disappeared.
			return
		}
	}
	var auxiliaryPIDs, sharedPIDs map[int]bool
	if l.ClassifyServiceProcesses != nil {
		auxiliaryPIDs, sharedPIDs = l.ClassifyServiceProcesses(treePIDs)
	}

	// Read only this run's hints, including when a restart races a slow probe.
	var logPorts map[int]bool
	l.mu.Lock()
	if rs := l.runs[appID]; rs != nil && rt.RunID == rs.runID {
		logPorts = maps.Clone(rs.candidatePorts)
	}
	l.mu.Unlock()

	// before 快照里的端口集合（时间窗下界：这些端口是"早就存在"的）
	beforePorts := map[int]bool{}
	for _, b := range before {
		beforePorts[b.Port] = true
	}

	// starting 阶段每轮打摘要；已 running 后降低频率（每 10 轮）
	curStatus := rt.GetStatus()
	shouldSummary := curStatus == app.StatusStarting || scanRound%10 == 1
	if col != nil && shouldSummary {
		alive := !isProcessGone(rt.RootPID)
		col.Debug(fmt.Sprintf("[发现#%d] status=%s rootAlive=%v treePIDs=%d systemListeners=%d logPorts=%v",
			scanRound, curStatus, alive, len(treePIDs), len(all), keysOfInt(logPorts)))
		if curStatus == app.StatusStarting && len(treePIDs) <= 1 && len(logPorts) == 0 && scanRound >= 2 {
			col.Debug(fmt.Sprintf("[发现#%d] 进程树仅 root、日志未出现 URL——可能仍在装依赖/编译，或输出未走到 ConPTY", scanRound))
		}
	}

	round := &runListeners{verified: true, owned: map[int]bool{}, foreign: map[int]bool{}}
	var candidates []probe.PortListener
	for _, p := range all {
		if !probe.LocalListener(p) {
			continue
		}
		_, ownedByTree := treePIDs[p.PID]
		// 证据2：日志提到该端口，且是启动后新出现的（时间窗约束）
		inLog := logPorts[p.Port]
		isNew := !beforePorts[p.Port] // 不在启动前快照里 = 启动后新出现
		logEvidence := inLog && isNew
		if !ownedByTree && (authoritative || !logEvidence) {
			round.foreign[p.Port] = true
			continue
		}
		// Shared proxies can serve unrelated containers. Never probe or publish
		// their other ports based on process ancestry or guessed hints alone.
		if sharedPIDs[p.PID] && declaredRoles[p.Port] == "" {
			declared := readiness != nil && (readiness.urls[p.Port] != "" || logbus.PortFromURL(readiness.openURL) == p.Port)
			if !declared && !(logEvidence && hintedPorts[p.Port]) {
				round.foreign[p.Port] = true
				continue
			}
		}
		candidates = append(candidates, p)
	}
	// localhost may resolve to either address family. If one owner is foreign,
	// neither the health checker nor the browser should try this port.
	owned := candidates[:0]
	for _, p := range candidates {
		if !round.foreign[p.Port] && !round.owned[p.Port] {
			round.owned[p.Port] = true
			owned = append(owned, p)
		}
	}
	if readiness != nil {
		readiness.listeners = round
	}
	existing, err := l.retireAuxiliaryServices(rt.RunID, owned, col)
	if err != nil {
		return
	}

	registered := 0
	for _, p := range owned {
		_, ownedByTree := treePIDs[p.PID]
		inLog := logPorts[p.Port]
		logEvidence := inLog && !beforePorts[p.Port]
		scope := discoveredServiceScope(readiness, p.Port, auxiliaryPIDs[p.PID], inLog || hintedPorts[p.Port] || declaredRoles[p.Port] != "" || manualRoles[p.Port] != "")
		if svc := existing[p.Port]; svc != nil {
			// A shared process snapshot can arrive after the first observation.
			// Refresh classification for still-live ports before health aggregation.
			if auxiliaryPIDs[p.PID] && svc.StatusScope != scope {
				if err := l.Store.UpdateServiceStatusScope(svc.ID, scope); err == nil && l.Hub != nil {
					l.Hub.BroadcastStatus(appID, rt.RunID, "", "")
				}
			}
			continue
		}
		url := probe.JoinHostPort("localhost", p.Port)
		var roleResponse *probe.HealthResult
		if !isServicePort(p.Port, logEvidence, declaredRoles[p.Port], hintedPorts[p.Port], nil) {
			roleResponse = l.probeRole(url)
			root := roleResponse
			if root != nil && root.StatusCode > 0 && !root.Reachable {
				// API-only servers may have no root route. Require a successful
				// health endpoint instead of treating every HTTP error as a service.
				root = l.probeService(url)
			}
			if !isServicePort(p.Port, logEvidence, declaredRoles[p.Port], hintedPorts[p.Port], root) {
				if col != nil {
					col.Debug(fmt.Sprintf("[发现] 跳过端口 %d pid=%d（树归属=%v 日志证据=%v 但非服务端口）", p.Port, p.PID, ownedByTree, logEvidence))
				}
				continue
			}
		}
		role, conf := l.ClassifyService(rt.RunID, p.Port, declaredRoles[p.Port], roleResponse)
		roleStr := string(role)
		roleSource := store.RoleSourceAuto
		// 还原用户上次手动标注的角色（按端口匹配，重启后保留）。
		if manualRole, ok := manualRoles[p.Port]; ok {
			roleStr = manualRole
			roleSource = store.RoleSourceManual
			conf = probe.ConfHigh // manual 视为高置信，跳过异步升级
		}
		evidence := "process-tree"
		if logEvidence && ownedByTree {
			evidence = "process-tree+log"
		} else if logEvidence {
			evidence = "log-url"
		}
		svc := &store.AppService{
			ID:          app.NewID(),
			AppID:       appID,
			AppRunID:    rt.RunID,
			Port:        p.Port,
			URL:         url,
			Health:      "unknown",
			DetectedAt:  time.Now().UTC().Format(time.RFC3339),
			Role:        roleStr,
			RoleSource:  roleSource,
			StatusScope: scope,
		}
		saved, err := l.Store.RecordDiscoveredService(svc)
		if err != nil {
			if col != nil {
				col.Warn(fmt.Sprintf("[发现] 保存服务 %d 失败：%v", p.Port, err))
			}
			continue
		}
		if !saved {
			return
		}
		registered++
		if col != nil {
			col.Info(fmt.Sprintf("[发现] 登记服务 port=%d url=%s role=%s source=%s evidence=%s pid=%d scope=%s",
				p.Port, url, roleStr, roleSource, evidence, p.PID, scope))
		}
		if l.Hub != nil {
			l.Hub.BroadcastURL(appID, url, []int{p.Port})
		}
		// 异步用 HTTP 响应头升级 role（仅当当前置信度不足 High，即非 DB 端口/非 manual）。
		if roleResponse == nil && conf < probe.ConfHigh {
			go l.refineRoleWithProbe(rt, svc.ID, p.Port, url)
		}
	}
	if col != nil && registered > 0 {
		col.Debug(fmt.Sprintf("[发现#%d] 本轮新登记 %d 个服务", scanRound, registered))
	}
}

func isServicePort(port int, logEvidence bool, declaredRole probe.Role, hinted bool, root *probe.HealthResult) bool {
	if logEvidence || declaredRole != "" || hinted || (root != nil && root.Reachable) {
		return true
	}
	role, _ := probe.Classify(probe.ClassifyInput{Port: port})
	return role == probe.RoleDatabase
}

func serviceStatusScope(readiness *startupReadiness, port int) string {
	if readiness != nil && len(readiness.urls) > 0 && readiness.urls[port] == "" {
		return "auxiliary"
	}
	return "required"
}

func discoveredServiceScope(readiness *startupReadiness, port int, internalWorker, explicit bool) string {
	if readiness != nil && len(readiness.urls) > 0 {
		return serviceStatusScope(readiness, port)
	}
	if internalWorker && !explicit {
		return "auxiliary"
	}
	return "required"
}

func (l *Launcher) retireAuxiliaryServices(runID string, listeners []probe.PortListener, col *logbus.Collector) (map[int]*store.AppService, error) {
	listening := map[int]bool{}
	for _, p := range listeners {
		listening[p.Port] = true
	}
	services, err := l.Store.ListServicesByRun(runID)
	if err != nil {
		return nil, err
	}
	existing := make(map[int]*store.AppService, len(services))
	for _, svc := range services {
		existing[svc.Port] = svc
		if svc.StatusScope == "auxiliary" && !listening[svc.Port] {
			if err := l.Store.DeleteAuxiliaryService(svc.ID); err == nil && col != nil {
				col.Info(fmt.Sprintf("[发现] 辅助端口 %d 已关闭，移出当前服务列表", svc.Port))
			}
		}
	}
	return existing, nil
}

const (
	healthyCheckInterval    = 15 * time.Second
	healthRetryInterval     = 3 * time.Second
	healthFailureThreshold  = 2
	startupFailureThreshold = 5
)

// Only this round's positively attributed listeners may be probed.
type runListeners struct {
	verified       bool
	owned, foreign map[int]bool
}

func (r *startupReadiness) listenerFailure(port int) string {
	if r == nil || r.listeners == nil {
		return ""
	}
	if !r.listeners.verified {
		return "owner_unverified"
	}
	if r.listeners.foreign[port] {
		return "owner_changed"
	}
	if !r.listeners.owned[port] {
		return "listener_missing"
	}
	return ""
}

// serviceHealthCheck 的重试计数和时间只属于一次运行，不跨重启或项目共享。
type serviceHealthCheck struct {
	nextCheck    time.Time
	failures     int
	lostListener bool
}
