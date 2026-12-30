// Package launcher 是编排层：把 adapter / proc / logbus / probe / store / 状态机串成一个完整的
// 启动—观测—停止闭环。它是 api 层之下、各基础模块之上的"指挥者"。
package launcher

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/launcher-sidecar/internal/adapter"
	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/diagnostics"
	"github.com/launcher-sidecar/internal/entry"
	"github.com/launcher-sidecar/internal/importer"
	"github.com/launcher-sidecar/internal/logbus"
	"github.com/launcher-sidecar/internal/portoverride"
	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/proc"
	"github.com/launcher-sidecar/internal/recovery"
	"github.com/launcher-sidecar/internal/security"
	"github.com/launcher-sidecar/internal/store"
)

// Launcher 持有所有依赖，提供 Start/Stop/Restart。
type Launcher struct {
	Store       *store.Store
	Manager     *app.Manager
	Hub         *logbus.Hub
	Registry    *adapter.Registry
	Diagnostics *diagnostics.Service
	BeforeStart func(context.Context, *store.App, recovery.LaunchScope) error
	OnSpawn     func()
	// Service discovery may narrow a native Job at known project boundaries.
	// This never changes the process group's lifetime or stop ownership.
	FilterServiceProcesses   func(string, map[int]uint64) map[int]uint64
	ClassifyServiceProcesses func(map[int]uint64) (auxiliary, shared map[int]bool)
	startProcess             func(context.Context, *proc.PreparedCommand, func([]string)) (*proc.Handle, error)

	// 每个 appID 的活跃编排上下文，停止时取用
	mu   sync.Mutex
	runs map[string]*runState
}

// runState 一个 app 当前启动的运行态（进程句柄 + collector + cancel）。
type runState struct {
	scan           chan struct{}
	runID          string
	exitDone       chan struct{}
	stopIdentities map[int]uint64
	handle         *proc.Handle
	collector      *logbus.Collector
	cancel         context.CancelFunc
	scope          recovery.LaunchScope
	rootPID        int
	candidatePorts map[int]bool
}

// New 创建 launcher。运行参数在每次操作时读取，保存后无需重启后台。
func New(s *store.Store, m *app.Manager, hub *logbus.Hub, reg *adapter.Registry) *Launcher {
	_ = reconcileDeclaredRoles(s)
	l := &Launcher{
		Store: s, Manager: m, Hub: hub, Registry: reg,
		runs:         map[string]*runState{},
		startProcess: proc.StartWithOutput,
	}
	return l
}

// reconcileDeclaredRoles 用新规则回填历史服务；manual 标注由存储层守卫，不会被覆盖。
func reconcileDeclaredRoles(s *store.Store) error {
	apps, err := s.ListApps()
	if err != nil {
		return err
	}
	for _, a := range apps {
		roles := probe.DeclaredRoles(a.EntryScript)
		if len(roles) == 0 {
			continue
		}
		services, err := s.ListServicesByApp(a.ID)
		if err != nil {
			return err
		}
		for _, svc := range services {
			if role := roles[svc.Port]; role != "" {
				if _, err := s.UpdateServiceRoleIfAuto(svc.ID, string(role)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Start 启动一个已存在的 App。
// 流程：prepare -> 记录端口快照 -> 隐藏窗口 spawn(加入 Job Object) ->
// collector 接管日志 -> 状态 starting -> goroutine 等 ready/URL/健康 ->
// running/degraded；进程退出 -> stopped/failed。
func (l *Launcher) Start(ctx context.Context, appID string) error {
	return l.start(ctx, appID, 0)
}

func (l *Launcher) StartTemporary(ctx context.Context, appID string, port int) error {
	if port < 1024 || port > 65535 {
		return fmt.Errorf("无效的临时端口")
	}
	return l.start(ctx, appID, port)
}

func (l *Launcher) start(ctx context.Context, appID string, temporaryPort int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a, err := l.Store.GetApp(appID)
	if err != nil {
		return fmt.Errorf("get app: %w", err)
	}
	if a == nil {
		return fmt.Errorf("app not found: %s", appID)
	}
	if l.Manager.Registry.IsRunning(appID) {
		return fmt.Errorf("app already running: %s", appID)
	}
	text, err := entry.ReadText(a.EntryScript)
	if a.ScriptHash != "" && (err != nil || security.HashText(text) != a.ScriptHash) {
		return fmt.Errorf("启动文件已变化或无法读取，请重新检查后启动")
	}
	if err != nil && entry.IsScript(a.EntryScript) {
		return fmt.Errorf("启动就绪配置: %w", err)
	}
	directives, err := importer.ParseDirectives(text)
	if err != nil {
		return fmt.Errorf("启动就绪配置: %w", err)
	}
	readiness := &startupReadiness{urls: directives.Ready, openURL: directives.OpenURL}
	if temporaryPort != 0 {
		d, err := portoverride.InspectText(a, text)
		if err != nil {
			return err
		}
		a, err = portoverride.Apply(a, d, temporaryPort)
		if err != nil {
			return err
		}
	}

	gracePeriod := durationFromSetting(l.Store, "grace_period_seconds", 8)
	if a.TemporaryPort != nil && a.HealthURL != "" {
		readiness.urls[a.TemporaryPort.Port] = a.HealthURL
	}

	// prepare：优先用 App 自存的 cmd/args（已确认的配置），否则走适配器重新 prepare
	cmd, args := a.Cmd, a.Args
	cwd, env := a.Cwd, a.Env
	preparedByAdapter := false
	if cmd == "" {
		ad := l.Registry.Get(a.AdapterType)
		if ad == nil {
			ad = l.Registry.Select(a.Cwd, a.EntryScript)
		}
		po, err := ad.Prepare(&adapter.PrepareInput{EntryScript: a.EntryScript, Cwd: a.Cwd, Env: a.Env, PortHints: a.PortHints})
		if err != nil {
			return fmt.Errorf("prepare: %w", err)
		}
		cmd, args, cwd, env = po.Cmd, po.Args, po.Cwd, po.Env
		preparedByAdapter = true
		a.Cmd, a.Args, a.Cwd, a.Env = cmd, args, cwd, env
		if a.TemporaryPort == nil {
			if err := l.Store.UpdateApp(a); err != nil {
				return fmt.Errorf("保存启动命令: %w", err)
			}
		}
	}

	scope := recovery.ScopeWithBindings(a, recovery.EntryBindings(a, text, directives))
	if l.BeforeStart != nil {
		if err := l.BeforeStart(ctx, a, scope); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Retain the last known services even when this attempt fails before discovery.
	oldSvcs, err := l.Store.ListLatestServicesByApp(appID)
	if err != nil {
		return fmt.Errorf("无法读取上次的服务记录: %w", err)
	}
	// 快照用户手动标注的角色（按端口），以便重启后还原到新 run 的服务上。
	manualRoles := map[int]string{}
	for _, s := range oldSvcs {
		if s.RoleSource == store.RoleSourceManual && s.Role != "" {
			manualRoles[s.Port] = s.Role
		}
	}
	if err := l.Store.PruneServiceHistory(appID); err != nil {
		return fmt.Errorf("retain service history: %w", err)
	}

	// 启动前端口快照（用于事后只看本进程树新增端口）
	beforePorts := probe.SnapshotListeners()

	runCtx, cancel := context.WithCancel(context.Background())
	runID := app.NewRunID()
	collector := logbus.NewCollector(l.Store, l.Hub, appID, runID)

	// 重要：先 CreateRun 再写日志，保证日志挂在有效 run 下，打开「查看日志」能查到。
	nowTime := time.Now()
	nowStr := nowTime.UTC().Format(time.RFC3339Nano)
	if err := l.Store.CreateRun(&store.AppRun{
		ID: runID, AppID: appID, PID: 0, RootPID: 0,
		Status: app.StatusStarting, StartedAt: nowStr,
	}); err != nil {
		cancel()
		return fmt.Errorf("create run: %w", err)
	}
	if l.Diagnostics != nil {
		collector.OnLog = func(_ *logbus.Collector, stream, level, text string) {
			l.Diagnostics.RecordProcessLine(appID, runID, stream, level, text)
		}
		l.Diagnostics.Record(diagnostics.Event{
			AppID: appID, RunID: runID, Kind: "lifecycle", Severity: "info", Source: "launcher",
			Operation: "app.start", Stage: "spawn", Status: "started", Message: "开始启动项目",
			Context: map[string]any{"adapterType": a.AdapterType, "preparedByAdapter": preparedByAdapter},
		})
	}

	// 启动诊断：配置摘要（用户排查 + AI 排错用）
	envKeys := make([]string, 0, len(env))
	for k := range env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	collector.Info(fmt.Sprintf("[启动] 项目=%s adapter=%s runId=%s", a.Name, a.AdapterType, runID))
	collector.Info(fmt.Sprintf("[启动] entry=%s", a.EntryScript))
	collector.Info(fmt.Sprintf("[启动] cwd=%s", cwd))
	collector.Info(fmt.Sprintf("[启动] cmd=%s args=%v preparedByAdapter=%v", cmd, args, preparedByAdapter))
	collector.Debug(fmt.Sprintf("[启动] portHints=%v healthUrl=%q envKeys=%v", a.PortHints, a.HealthURL, envKeys))
	if a.TemporaryPort != nil {
		collector.Info(fmt.Sprintf("[临时端口] :%d → :%d，仅本次运行；原配置未修改，未关闭任何占用程序", a.TemporaryPort.OriginalPort, a.TemporaryPort.Port))
	}
	collector.Debug(fmt.Sprintf("[启动] 启动前系统监听端口数=%d grace=%ds",
		len(beforePorts), int(gracePeriod/time.Second)))

	// 在本次运行对象上收集启动期间的输出，句柄就绪之后才让其他操作看到它。
	rs := &runState{scope: scope, scan: make(chan struct{}, 1), runID: runID, collector: collector, cancel: cancel, exitDone: make(chan struct{})}

	// ParseLine emits EventPortListen for both explicit URLs and port-only
	// messages. Keep one hint per port, never a growing list of request URLs.
	rs.candidatePorts = make(map[int]bool)
	collector.OnEvent = func(_ *logbus.Collector, ev logbus.Event) {
		if ev.Kind != logbus.EventPortListen || ev.Port <= 0 {
			return
		}
		l.mu.Lock()
		seen := rs.candidatePorts[ev.Port]
		rs.candidatePorts[ev.Port] = true
		l.mu.Unlock()
		if !seen {
			collector.Info(fmt.Sprintf("[日志解析] 发现端口: %d", ev.Port))
		}
	}
	// 用 ConPTY 启动（提供完整伪控制台，让 timeout/pause/Ctrl+C 等正常工作）。
	// ConPTY 不区分 stdout/stderr，统一走 OnOutput（logbus 会按内容推断级别）。
	collector.Info("[启动] 正在创建进程（当前用户 ConPTY，无需管理员权限）...")
	// A process survey or a database write may have taken seconds. Never
	// launch a script that changed after its hash and bindings were checked.
	if a.ScriptHash != "" || entry.IsScript(a.EntryScript) {
		if current, readErr := entry.ReadText(a.EntryScript); readErr != nil || current != text {
			err = fmt.Errorf("启动文件已变化或无法读取，请重新检查后启动")
		}
	}
	var handle *proc.Handle
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		handle, err = l.startProcess(runCtx, &proc.PreparedCommand{Cmd: cmd, Args: args, Cwd: cwd, Env: env}, collector.OnOutput)
	}
	if err != nil {
		collector.Error(fmt.Sprintf("[启动] 创建进程失败: %v", err))
		collector.Finish()
		if l.Diagnostics != nil {
			l.Diagnostics.Record(diagnostics.Event{
				AppID: appID, RunID: runID, Kind: "error", Severity: "error", Source: "launcher",
				Operation: "app.start", Stage: "spawn", Status: "failed", ErrorCode: "spawn_failed",
				DurationMS: time.Since(nowTime).Milliseconds(), Message: err.Error(),
			})
		}
		code := -1
		cancel()
		if persistErr := l.Store.RecordRunStatus(appID, runID, app.StatusFailed, &code); persistErr != nil {
			return fmt.Errorf("spawn: %w (记录启动结果失败: %w)", err, persistErr)
		}
		return fmt.Errorf("spawn: %w", err)
	}

	pid := handle.PID()
	if err := l.Store.UpdateRunPID(runID, pid, pid); err != nil {
		// The live handle is still authoritative. Keep it available for Stop.
		collector.Warn(fmt.Sprintf("[启动] 无法保存进程号 %d: %v", pid, err))
	}

	rt := &app.Runtime{
		AppID: appID, RunID: runID, PID: pid, RootPID: pid,
		RootCreated:   handle.IdentityCreated(),
		ProcessHandle: handle,
		Status:        app.StatusStarting, StartedAt: nowTime,
		TemporaryPort: a.TemporaryPort, OpenURL: readiness.openURL,
	}
	rs.handle, rs.rootPID = handle, pid
	l.mu.Lock()
	l.runs[appID] = rs
	l.mu.Unlock()
	l.Manager.Registry.Set(appID, rt)
	if l.OnSpawn != nil {
		l.OnSpawn()
	}

	collector.Info(fmt.Sprintf("[启动] 进程已创建 pid=%d rootPid=%d status=starting", pid, pid))
	if l.Diagnostics != nil {
		l.Diagnostics.Record(diagnostics.Event{
			AppID: appID, RunID: runID, Kind: "performance", Severity: "info", Source: "launcher",
			Operation: "app.spawn", Stage: "spawn", Status: "succeeded",
			DurationMS: time.Since(nowTime).Milliseconds(), Message: "项目进程已创建",
			Context: map[string]any{"pid": pid},
		})
	}

	// 后台监听进程退出
	handle.OnRootExit = func(code int, children bool) {
		if code == 0 && children {
			collector.Info("[托管] 启动脚本已结束，后台进程仍在运行；RunDock 继续监测，可正常停止或重启")
		} else if code == 0 && rt.GetStatus() == app.StatusStarting {
			collector.Warn("[退出] 启动脚本已结束，未留下可托管的后台进程；如果服务由系统服务或容器启动，请使用对应的管理入口")
		}
	}
	go func() { defer close(rs.exitDone); l.watchExit(rt, rs) }()

	// 后台：多服务发现 + 健康检查 + 综合状态（替代旧的单服务 watchHealth/observePorts）
	hintedPorts := map[int]bool{}
	for _, port := range a.PortHints {
		hintedPorts[port] = true
	}
	go l.watchServices(runCtx, rs.scan, appID, rt, beforePorts, manualRoles, probe.DeclaredRolesIn(a.EntryScript, text), hintedPorts, collector, readiness)

	return nil
}

// ActiveScope is fixed at launch, even if a user later edits the project.
func (l *Launcher) ActiveScope(rt *app.Runtime) (recovery.LaunchScope, error) {
	l.mu.Lock()
	rs := l.runs[rt.AppID]
	l.mu.Unlock()
	if rs != nil && rs.runID == rt.RunID {
		return rs.scope, nil
	}
	peer, err := l.Store.GetApp(rt.AppID)
	if err != nil || peer == nil {
		return recovery.LaunchScope{}, err
	}
	return recovery.ScopeOf(peer), nil
}

// durationFromSetting 读 settings 里的秒数配置。
func durationFromSetting(s *store.Store, key string, def int) time.Duration {
	v := s.GetSetting(key, strconv.Itoa(def))
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		n = def
	}
	return time.Duration(n) * time.Second
}
