package api

import (
	"context"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/launcher-sidecar/internal/accesslink"
	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/launcher"
	"github.com/launcher-sidecar/internal/probe"
	"github.com/launcher-sidecar/internal/projecticon"
	"github.com/launcher-sidecar/internal/store"
)

// ----- 请求/响应体 -----

type createAppBody struct {
	AccessLinks []accesslink.Link `json:"accessLinks"`
	Name        string            `json:"name"`
	EntryScript string            `json:"entryScript"`
	Cwd         string            `json:"cwd"`
	AdapterType string            `json:"adapterType"`
	Cmd         string            `json:"cmd"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	Tags        []string          `json:"tags"`
	GroupID     *string           `json:"groupId"`
	PortHints   []int             `json:"portHints"`
	HealthURL   string            `json:"healthUrl"`
	ScriptHash  string            `json:"scriptHash"`
	SortOrder   int               `json:"sortOrder"`
	CardColor   string            `json:"cardColor"`
}

type updateAppBody struct {
	AccessLinks *[]accesslink.Link `json:"accessLinks"`
	Name        *string            `json:"name"`
	EntryScript *string            `json:"entryScript"`
	Cwd         *string            `json:"cwd"`
	AdapterType *string            `json:"adapterType"`
	Cmd         *string            `json:"cmd"`
	Args        *[]string          `json:"args"`
	Env         *map[string]string `json:"env"`
	Tags        *[]string          `json:"tags"`
	GroupID     *string            `json:"groupId"`
	PortHints   *[]int             `json:"portHints"`
	HealthURL   *string            `json:"healthUrl"`
	CardColor   *string            `json:"cardColor"`
}

func applyUpdate(a *store.App, b *updateAppBody) {
	if b.AccessLinks != nil {
		a.AccessLinks = *b.AccessLinks
	}
	if b.Name != nil {
		a.Name = *b.Name
	}
	if b.Cwd != nil {
		a.Cwd = *b.Cwd
	}
	if b.AdapterType != nil {
		a.AdapterType = *b.AdapterType
	}
	if b.Cmd != nil {
		a.Cmd = *b.Cmd
	}
	if b.Args != nil {
		a.Args = *b.Args
	}
	if b.Env != nil {
		a.Env = *b.Env
	}
	if b.Tags != nil {
		a.Tags = *b.Tags
	}
	if b.GroupID != nil {
		if *b.GroupID == "" {
			a.GroupID = nil
		} else {
			a.GroupID = b.GroupID
		}
	}
	if b.PortHints != nil {
		a.PortHints = *b.PortHints
	}
	if b.HealthURL != nil {
		a.HealthURL = *b.HealthURL
	}
	if b.CardColor != nil {
		a.CardColor = *b.CardColor
	}
}

// appView 把 App 与其运行态拼成前端需要的视图。
func appView(a *store.App, s *Server) map[string]any {
	known, err := s.Store.ListLatestServicesByApp(a.ID)
	return s.projectView(a, known, err, s.readUpdateRecovery().forApp(s, a))
}

func (s *Server) projectView(a *store.App, knownServices []*store.AppService, historyErr error, update *projectUpdateRecovery) map[string]any {
	row := map[string]any{
		"id":            a.ID,
		"iconUrl":       "/api/apps/" + url.PathEscape(a.ID) + "/icon?v=" + projecticon.Key(a.Cwd, a.EntryScript),
		"name":          a.Name,
		"entryScript":   a.EntryScript,
		"cwd":           a.Cwd,
		"adapterType":   a.AdapterType,
		"cmd":           a.Cmd,
		"args":          a.Args,
		"env":           a.Env,
		"tags":          a.Tags,
		"portHints":     a.PortHints,
		"healthUrl":     a.HealthURL,
		"scriptHash":    a.ScriptHash,
		"confirmed":     a.Confirmed,
		"createdAt":     a.CreatedAt,
		"lastStartedAt": a.LastStartedAt,
		"lastUrl":       a.LastURL,
		"sortOrder":     a.SortOrder,
		"cardColor":     a.CardColor,
		"accessLinks":   a.AccessLinks,
	}
	if a.GroupID != nil {
		row["groupId"] = *a.GroupID
	}
	// 运行态优先于缓存状态
	status := app.StatusStopped
	if a.LastStatus == app.StatusFailed {
		status = app.StatusFailed
	}
	runID := ""
	pid := 0
	rt, active := s.Manager.Registry.Get(a.ID)
	if active {
		status = rt.GetStatus()
		runID = rt.RunID
		pid = rt.PID
		if s.Manager.Registry.IsRunning(a.ID) && rt.TemporaryPort != nil {
			row["temporaryPort"] = rt.TemporaryPort
		}
	}
	if status == app.StatusStopped || status == app.StatusFailed {
		runID, pid = "", 0
	}
	row["status"] = status
	row["runId"] = runID
	row["pid"] = pid
	// Only this active run can report live services; retain historical rows for logs.
	services := []*store.AppService{}
	if runID != "" {
		// LatestServices already returned the newest record per port. Only
		// the current run can add one, and older ports stay in knownServices.
		for _, svc := range knownServices {
			if svc.AppRunID == runID {
				services = append(services, svc)
			}
		}
	}
	row["services"] = services
	if knownServices == nil {
		knownServices = []*store.AppService{}
	}
	row["knownServices"] = knownServices
	if runID != "" && rt.ProcessHandle != nil {
		row["lastUrl"] = launcher.PreferredServiceURL(rt.OpenURL, a.LastURL, services)
	} else if len(services) > 0 || s.webEntries == nil {
		row["lastUrl"] = launcher.PreferredOpenURL(a.EntryScript, a.LastURL, services)
	}
	if check := s.observeWithHistory(a, knownServices, historyErr); check != nil {
		row["runtimeCheck"] = check
		switch check.State {
		case "checking", "unknown":
			row["status"] = check.State
		case "running":
			row["status"], row["pid"], row["services"] = "running", check.PID, check.Services
			// Historical URLs whose ports are no longer listening are not live entries.
			row["lastUrl"] = launcher.PreferredServiceURL(check.OpenURL, "", check.Services)
		}
	}
	s.applyWebEntries(a, row)
	row["updateRecovery"] = update
	return row
}

// ----- 操作 -----

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request, id string) {
	s.launchProject(w, r, id, false)
}

func (s *Server) handleRestart(w http.ResponseWriter, r *http.Request, id string) {
	s.launchProject(w, r, id, true)
}

func (s *Server) launchProject(w http.ResponseWriter, r *http.Request, id string, restart bool) {
	if !s.beginOperation(w, r, id, !restart) {
		return
	}
	defer s.endOperation(id)
	start, action := s.Launcher.Start, "started"
	if restart {
		if s.rejectUnmanagedControl(w, id) {
			return
		}
		resume, err := s.Publisher.BeginProjectRestart()
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
		defer resume()
		start, action = s.Launcher.Restart, "restarted"
	}
	var body struct {
		ConfirmedScriptHash string `json:"confirmedScriptHash"`
	}
	_ = readJSONOptional(r, &body)
	// Confirmation and resource reservations must precede stopping the old run.
	outcome, err := s.runPreflight(w, id, body.ConfirmedScriptHash)
	if err != nil || outcome == outcomeAbort || r.Context().Err() != nil {
		return
	}
	a, err := s.Store.GetApp(id)
	if err != nil || a == nil {
		writeError(w, 409, "无法确认项目启动配置")
		return
	}
	if !s.operations.claim(a) {
		writeError(w, 409, "同一项目目录或端口已有启停操作，请稍后重试")
		return
	}
	ctx := r.Context()
	if restart {
		// After stopping the old process, a closed tab must not cancel the replacement.
		ctx = context.WithoutCancel(ctx)
	}
	if err := start(ctx, id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.startResponse(id, outcome, action))
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request, id string) {
	if !s.beginOperation(w, r, id, false) {
		return
	}
	defer s.endOperation(id)
	if s.rejectUnmanagedControl(w, id) {
		return
	}
	if err := s.Launcher.Stop(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	response := map[string]any{"stopped": true}
	if a, err := s.Store.GetApp(id); err == nil && a != nil {
		response["app"] = appView(a, s)
	}
	writeJSON(w, http.StatusOK, response)
}

// POST /api/apps/stop-all 停止所有正在运行的项目（退出前清理用）。
func (s *Server) handleStopAll(w http.ResponseWriter, r *http.Request) {
	if !s.startupMu.TryLock() {
		writeError(w, 409, "已有启停操作进行中，请稍后重试")
		return
	}
	defer s.startupMu.Unlock()
	if s.rejectUpdateRecovery(w, "") {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	stopped := s.Launcher.StopAll()
	writeJSON(w, http.StatusOK, map[string]int{"stopped": stopped})
}

// GET /api/apps/{id}/logs?since=<id>&before=<id>&limit=<n>&keyword=<kw>
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// 取最近 run
	run, err := s.Store.GetLatestRun(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if run == nil {
		writeJSON(w, http.StatusOK, map[string]any{"logs": []any{}, "runId": ""})
		return
	}
	q := r.URL.Query()
	since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 500
	}
	logs, err := s.Store.LogPage(run.ID, q.Get("keyword"), since, before, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if logs == nil {
		logs = []*store.LogEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs, "runId": run.ID})
}

func (s *Server) handlePorts(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	run, _ := s.Store.GetLatestRun(id)
	if run == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	ports, _ := s.Store.ListPorts(run.ID)
	if ports == nil {
		ports = []*store.PortEntry{}
	}
	writeJSON(w, http.StatusOK, ports)
}

// POST /api/apps/{id}/open-url { url? } 用系统默认浏览器打开（优先 app.last_url 或 body.url）。
func (s *Server) handleOpenURL(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	a, err := s.Store.GetApp(id)
	if err != nil || a == nil {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	var body struct {
		URL string `json:"url"`
	}
	_ = readJSON(r, &body)
	url := body.URL
	if url == "" {
		url, _ = appView(a, s)["lastUrl"].(string)
	}
	if url == "" {
		writeError(w, http.StatusBadRequest, "尚未发现可打开的网页，请稍后重试；扩展或接口服务可能没有网页入口。")
		return
	}
	var runID string
	if s.Manager != nil && s.Manager.Registry.IsRunning(id) {
		if rt, ok := s.Manager.Registry.Get(id); ok {
			runID = rt.RunID
		}
	}
	if !s.ownsWebAddress(a, runID, url) {
		writeError(w, http.StatusConflict, "端口归属已变化或暂时无法确认，请等待项目状态刷新。")
		return
	}
	// Recheck the exact requested page on click: a cached green card cannot
	// guarantee that the process or route is still available now.
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if result := probe.CheckWebEntry(ctx, url); result.State != "available" {
		message := "网页暂时无法连接，请确认项目已启动后重试。"
		if result.State == "not_page" {
			message = "这个地址没有网页页面，可能是扩展或接口服务。请使用项目的其他网页入口。"
		}
		writeError(w, http.StatusConflict, message)
		return
	}
	if err := openExternal(url); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"opened": url})
}

// POST /api/apps/{id}/open-dir 用资源管理器打开工作目录。
func (s *Server) handleOpenDir(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	a, err := s.Store.GetApp(id)
	if err != nil || a == nil {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	dir := a.Cwd
	if dir == "" {
		dir = filepath.Dir(a.EntryScript)
	}
	if err := openExternal(dir); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"opened": dir})
}

// PATCH /api/apps/{id}/services/{sid}/role { role: "frontend" }
// 手动设置服务角色，锁定为 manual（自动识别不再覆盖）。
func (s *Server) handleServiceRole(w http.ResponseWriter, r *http.Request, appID, sid string) {
	if r.Method != http.MethodPatch {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Role string `json:"role"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	switch body.Role {
	case store.RoleFrontend, store.RoleBackend, store.RoleDatabase, store.RoleUnknown:
		// ok
	default:
		writeError(w, http.StatusBadRequest, "invalid role: "+body.Role)
		return
	}
	svc, err := s.Store.GetService(sid)
	if err != nil || svc == nil || svc.AppID != appID {
		writeError(w, http.StatusNotFound, "service not found")
		return
	}
	if err := s.Store.SetServiceRole(sid, body.Role); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcastServices(appID)
	writeJSON(w, http.StatusOK, map[string]string{"role": body.Role, "roleSource": store.RoleSourceManual})
}

// POST /api/apps/{id}/services/{sid}/reidentify
// 强制重新识别：重置为 auto，用端口 + HTTP 响应头重新 classify。
func (s *Server) handleServiceReidentify(w http.ResponseWriter, r *http.Request, appID, sid string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	svc, err := s.Store.GetService(sid)
	if err != nil || svc == nil || svc.AppID != appID {
		writeError(w, http.StatusNotFound, "service not found")
		return
	}
	// A cached address is not permission to probe a new owner. A slow
	// response must not undo another manual edit or revive a superseded run.
	current := func() bool {
		rt, ok := s.Manager.Registry.Get(appID)
		return ok && svc.AppRunID == rt.RunID && s.Launcher.OwnsListener(rt, svc.Port)
	}
	if !current() {
		writeError(w, http.StatusConflict, "端口归属已变化或暂时无法确认，请等待项目状态刷新。")
		return
	}
	a, err := s.Store.GetApp(appID)
	if err != nil || a == nil {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	// A role is determined at the service root, not an old page path.
	hr := probe.CheckRole(ctx, probe.JoinHostPort("localhost", svc.Port))
	role, _ := s.Launcher.ClassifyService(svc.AppRunID, svc.Port, probe.DeclaredRoles(a.EntryScript)[svc.Port], hr)
	if r.Context().Err() != nil {
		return
	}
	if !current() {
		writeError(w, http.StatusConflict, "端口归属已变化或暂时无法确认，请等待项目状态刷新。")
		return
	}
	updated, err := s.Store.ResetServiceRoleToAuto(svc, string(role))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !updated {
		writeError(w, http.StatusConflict, "服务角色已变化，请刷新后重试。")
		return
	}
	s.broadcastServices(appID)
	writeJSON(w, http.StatusOK, map[string]string{"role": string(role), "roleSource": store.RoleSourceAuto})
}

func (s *Server) broadcastServices(appID string) {
	if s.Hub == nil {
		return
	}
	rt, ok := s.Manager.Registry.Get(appID)
	if !ok || !s.Manager.Registry.IsRunning(appID) {
		s.Hub.BroadcastStatus(appID, "", "", "")
		return
	}
	if current, err := s.Store.ListServicesByRun(rt.RunID); err == nil {
		s.Hub.BroadcastServices(appID, rt.RunID, current)
	}
}

// openExternal 跨平台打开 URL 或目录。
func openExternal(target string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
	case "darwin":
		return exec.Command("open", target).Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
}

// ----- 字符串/切片默认值工具 -----

func defaultStrings(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}

func defaultEnv(e map[string]string) map[string]string {
	if e == nil {
		return map[string]string{}
	}
	return e
}

func dirOf(p string) string {
	if p == "" {
		return ""
	}
	d := filepath.Dir(p)
	if d == "" || d == "." {
		return ""
	}
	return d
}
