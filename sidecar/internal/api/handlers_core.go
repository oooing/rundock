package api

import (
	"cmp"
	"net/http"

	"github.com/launcher-sidecar/internal/accesslink"
	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/importer"
	"github.com/launcher-sidecar/internal/store"
)

// GET /api/health -> 健康检查（前端探活 + 判断 sidecar 已就绪）。
var BuildVersion = "dev"

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status":       "ok",
		"apiVersion":   "2",
		"capabilities": "release-v2",
		"instanceId":   s.instanceID,
		"version":      BuildVersion,
	})
}

// POST /api/import { scriptPath } -> Candidate（候选配置 + 风险），只读不执行。
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		ScriptPath string `json:"scriptPath"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if body.ScriptPath == "" {
		writeError(w, http.StatusBadRequest, "scriptPath required")
		return
	}
	cand, err := importer.Import(body.ScriptPath, s.Registry)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if key := importer.EntryFingerprint(cand.EntryScript); key != "" {
		target := importer.EntryLaunchTarget(cand.EntryScript)
		apps, err := s.Store.ListApps()
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		for _, a := range apps {
			if importer.EntryFingerprint(a.EntryScript) == key {
				cand.DuplicateApps = append(cand.DuplicateApps, importer.DuplicateApp{ID: a.ID, Name: a.Name})
			} else if target != "" && importer.EntryLaunchTarget(a.EntryScript) == target {
				cand.RelatedApps = append(cand.RelatedApps, importer.DuplicateApp{ID: a.ID, Name: a.Name})
			}
		}
	}
	writeJSON(w, http.StatusOK, cand)
}

// GET /api/apps -> 全部 app 列表（含运行态）。
// POST /api/apps -> 创建 app（确认后）。
func (s *Server) handleApps(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		apps, known, err := s.Store.Dashboard()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		update := s.readUpdateRecovery()
		out := make([]map[string]any, 0, len(apps))
		for _, a := range apps {
			row := s.projectView(a, known[a.ID], nil, update.forApp(s, a))
			out = append(out, row)
		}
		writeJSON(w, http.StatusOK, out)

	case http.MethodPost:
		var body createAppBody
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		links, err := accesslink.Normalize(body.AccessLinks)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		a := &store.App{
			AccessLinks: links,
			ID:          app.NewID(),
			Name:        body.Name,
			EntryScript: body.EntryScript,
			Cwd:         body.Cwd,
			AdapterType: cmp.Or(body.AdapterType, "batch"),
			Cmd:         body.Cmd,
			Args:        defaultStrings(body.Args),
			Env:         defaultEnv(body.Env),
			Tags:        defaultStrings(body.Tags),
			GroupID:     body.GroupID,
			PortHints:   body.PortHints,
			HealthURL:   body.HealthURL,
			ScriptHash:  body.ScriptHash,
			// 创建即视为已确认（用户在确认卡确认后才会 POST 创建）。
			Confirmed:     true,
			ConfirmedHash: body.ScriptHash,
			LastStatus:    app.StatusStopped,
			SortOrder:     body.SortOrder,
			CardColor:     body.CardColor,
		}
		if a.Cwd == "" {
			a.Cwd = dirOf(a.EntryScript)
		}
		if err := s.Store.CreateApp(a); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.runtimeMonitor.requestScan()
		writeJSON(w, http.StatusCreated, appView(a, s))

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// PATCH /api/apps/reorder { order: [appId...] } -> 原子更新卡片顺序。
func (s *Server) handleAppsReorder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Order []string `json:"order"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if len(body.Order) == 0 {
		writeError(w, http.StatusBadRequest, "order required")
		return
	}
	if err := s.Store.ReorderApps(body.Order); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"updated": len(body.Order)})
}

// /api/apps/{id} 子路由：GET/PATCH/DELETE + start/stop/restart/open-url/open-dir/logs。
func (s *Server) handleAppDetail(w http.ResponseWriter, r *http.Request) {
	id, rest := pathTail("/api/apps/", r.URL.Path)
	if id == "" {
		writeError(w, http.StatusNotFound, "app id required")
		return
	}
	// 批量动作（无具体 app id）：POST /api/apps/stop-all
	if id == "stop-all" && rest == "" {
		s.handleStopAll(w, r)
		return
	}
	if rest == "" {
		s.handleAppRoot(w, r, id)
		return
	}
	switch rest {
	case "icon":
		s.handleAppIcon(w, r, id)
	case "start":
		s.handleStart(w, r, id)
	case "startup-issue":
		s.handleStartupIssue(w, r, id)
	case "recover-ports":
		s.handleRecoverPorts(w, r, id)
	case "stop":
		s.handleStop(w, r, id)
	case "restart":
		s.handleRestart(w, r, id)
	case "restart-plan":
		s.handleRestartPlan(w, r, id)
	case "restart-confirm":
		s.handleRestartConfirm(w, r, id)
	case "logs":
		s.handleLogs(w, r, id)
	case "open-url":
		s.handleOpenURL(w, r, id)
	case "open-dir":
		s.handleOpenDir(w, r, id)
	case "ports":
		s.handlePorts(w, r, id)
	case "release/preflight":
		s.handleReleasePreflight(w, r, id)
	case "release/branch-sync":
		s.handleReleaseBranchSync(w, r, id)
	case "release/file-preview":
		s.handleReleaseFilePreview(w, r, id)
	case "release/ignore-file":
		s.handleReleaseIgnore(w, r, id)
	case "release/ignore-policy":
		s.handleManagedIgnores(w, r, id)
	case "release/finding-context":
		s.handleFindingContext(w, r, id)
	case "release/unstage":
		s.handleReleaseUnstage(w, r, id)
	case "release/notes-draft":
		s.handleReleaseNotesDraft(w, r, id)
	case "release-profile":
		s.handleReleaseProfile(w, r, id)
	case "release-config":
		s.handleReleaseConfig(w, r, id, false)
	case "release-config/scan":
		s.handleReleaseConfig(w, r, id, true)
	case "release-config/file":
		s.handleReleaseConfigFile(w, r, id)
	case "releases":
		s.handleAppReleases(w, r, id)
	case "local-builds":
		s.handleAppLocalBuilds(w, r, id)
	case "runtime-check":
		s.handleRuntimeCheck(w, r, id)
	case "port-resolution":
		s.handlePortResolution(w, r, id)
	case "resolve-ports":
		s.handleResolvePorts(w, r, id)
	case "temporary-port-start":
		s.handleTemporaryPortStart(w, r, id)
	default:
		// services/{sid}/role 与 services/{sid}/reidentify:多段子路径
		if sid, sub := pathTail("services/", rest); sid != "" {
			switch sub {
			case "role":
				s.handleServiceRole(w, r, id, sid)
			case "reidentify":
				s.handleServiceReidentify(w, r, id, sid)
			default:
				writeError(w, http.StatusNotFound, "unknown service subpath: "+sub)
			}
			return
		}
		writeError(w, http.StatusNotFound, "unknown subpath: "+rest)
	}
}

func (s *Server) handleAppRoot(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		a, err := s.Store.GetApp(id)
		if err != nil || a == nil {
			writeError(w, http.StatusNotFound, "app not found")
			return
		}
		writeJSON(w, http.StatusOK, appView(a, s))

	case http.MethodPatch:
		if !s.startupMu.TryLock() {
			writeError(w, 409, "已有启停操作进行中，请稍后重试")
			return
		}
		defer s.startupMu.Unlock()
		var body updateAppBody
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		launchChanged := body.EntryScript != nil || body.Cwd != nil || body.AdapterType != nil || body.Cmd != nil || body.Args != nil || body.Env != nil || body.PortHints != nil || body.HealthURL != nil
		if launchChanged && s.rejectUpdateRecovery(w, id) {
			return
		}
		a, err := s.Store.GetApp(id)
		if err != nil || a == nil {
			writeError(w, http.StatusNotFound, "app not found")
			return
		}
		if body.GroupID != nil && *body.GroupID != "" {
			groups, err := s.Store.ListGroups()
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			found := false
			for _, group := range groups {
				if group.ID == *body.GroupID {
					found = true
					break
				}
			}
			if !found {
				writeError(w, http.StatusBadRequest, "group not found")
				return
			}
		}
		if body.AccessLinks != nil {
			links, err := accesslink.Normalize(*body.AccessLinks)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			body.AccessLinks = &links
		}
		if body.EntryScript != nil && *body.EntryScript != "" && *body.EntryScript != a.EntryScript {
			if s.Manager.Registry.IsRunning(a.ID) {
				writeError(w, http.StatusConflict, "请先停止项目再更换启动文件")
				return
			}
			cand, err := importer.Import(*body.EntryScript, s.Registry)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			a.EntryScript = cand.EntryScript
			a.Cwd, a.AdapterType, a.Cmd, a.Args, a.Env, a.PortHints = cand.Cwd, cand.AdapterType, cand.Cmd, cand.Args, cand.Env, cand.PortHints
			// A file choice cannot confirm new content. Preflight alone may sync the hash.
			a.ScriptHash, a.ConfirmedHash, a.Confirmed = "", "", false
		}
		applyUpdate(a, &body)
		if err := s.Store.UpdateApp(a); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if launchChanged {
			s.runtimeMonitor.requestScan()
		}
		if s.Diagnostics != nil {
			s.Diagnostics.Invalidate(id)
		}
		writeJSON(w, http.StatusOK, appView(a, s))

	case http.MethodDelete:
		if !s.startupMu.TryLock() {
			writeError(w, 409, "已有启停操作进行中，请稍后重试")
			return
		}
		defer s.startupMu.Unlock()
		if s.rejectUpdateRecovery(w, id) {
			return
		}
		if err := s.Store.CheckRemovable(id); err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if s.Manager.Registry.IsRunning(id) {
			if err := s.Launcher.Stop(id); err != nil {
				writeError(w, http.StatusConflict, "项目未能停止，已保留项目："+err.Error())
				return
			}
			if s.Manager.Registry.IsRunning(id) {
				writeError(w, http.StatusConflict, "尚未确认项目已停止，已保留项目，请稍后重试")
				return
			}
		}
		if err := s.Store.DeleteApp(id); err != nil {
			status := http.StatusInternalServerError
			if err == store.ErrReleaseActive {
				status = http.StatusConflict
			}
			writeError(w, status, err.Error())
			return
		}
		if s.Diagnostics != nil {
			s.Diagnostics.Invalidate(id)
		}
		s.runtimeMonitor.requestScan()
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
