package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/launcher-sidecar/internal/app"
	"github.com/launcher-sidecar/internal/publisher"
	"github.com/launcher-sidecar/internal/store"
)

// GET|POST /api/groups ; /api/groups/{id} PATCH/DELETE
func (s *Server) handleGroups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		gs, err := s.Store.ListGroups()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if gs == nil {
			gs = []*store.Group{}
		}
		writeJSON(w, http.StatusOK, gs)
	case http.MethodPost:
		var body struct {
			Name  string   `json:"name"`
			Color string   `json:"color"`
			Order []string `json:"order"`
		}
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		g := &store.Group{ID: app.NewID(), Name: body.Name, Color: body.Color, Order: body.Order}
		if g.Order == nil {
			g.Order = []string{}
		}
		if err := s.Store.CreateGroup(g); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, g)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleGroupDetail(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/groups/")
	if id == "" {
		writeError(w, http.StatusNotFound, "group id required")
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var body struct {
			Name  *string   `json:"name"`
			Color *string   `json:"color"`
			Order *[]string `json:"order"`
		}
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		gs, err := s.Store.ListGroups()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		var g *store.Group
		for _, x := range gs {
			if x.ID == id {
				g = x
			}
		}
		if g == nil {
			writeError(w, http.StatusNotFound, "group not found")
			return
		}
		if body.Name != nil {
			g.Name = *body.Name
		}
		if body.Color != nil {
			g.Color = *body.Color
		}
		if body.Order != nil {
			g.Order = *body.Order
		}
		if err := s.Store.UpdateGroup(g); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, g)
	case http.MethodDelete:
		if err := s.Store.DeleteGroup(id); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// GET|PATCH /api/settings
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		m, err := s.Store.AllSettings()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, m)
	case http.MethodPatch:
		var body map[string]string
		if err := readJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := validateSettings(body); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.Store.UpdateSettings(body); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func validateSettings(body map[string]string) error {
	for key, max := range map[string]int{"grace_period_seconds": 120, "url_discover_timeout_seconds": 600} {
		if value, ok := body[key]; ok {
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || n > max {
				return fmt.Errorf("运行参数超出范围: %s", key)
			}
		}
	}

	return nil
}

// GET /api/export -> 导出 apps + groups + settings 的 JSON 快照。
func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	snap, err := s.Store.ExportConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// POST /api/import-config -> 导入 JSON 快照（合并：按 id upsert）。
func (s *Server) handleImportConfig(w http.ResponseWriter, r *http.Request) {
	if !s.startupMu.TryLock() {
		writeError(w, 409, "已有启停操作进行中，请稍后重试")
		return
	}
	defer s.startupMu.Unlock()
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// Older exports omit releaseProfiles. Ignore additional fields written
	// by newer releases, but never accept a partial or concatenated file.
	var snap *store.ConfigSnapshot
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&snap); err != nil || snap == nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "配置文件格式错误")
		return
	}
	if err := validateSettings(snap.Settings); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, p := range snap.ReleaseProfiles {
		if p == nil || p.AppID == "" {
			writeError(w, 400, "发布配置缺少项目 ID")
			return
		}
		if err := publisher.NormalizeProfile(p); err != nil {
			writeError(w, 400, err.Error())
			return
		}
	}
	if err := s.Store.MergeConfig(snap); err != nil {
		writeError(w, http.StatusBadRequest, "配置未导入，已保留原设置。"+err.Error())
		return
	}
	for _, a := range snap.Apps {
		if s.Diagnostics != nil {
			s.Diagnostics.Invalidate(a.ID)
		}
	}
	if s.runtimeMonitor != nil && len(snap.Apps) > 0 {
		s.runtimeMonitor.requestScan()
	}
	writeJSON(w, http.StatusOK, map[string]int{"apps": len(snap.Apps), "groups": len(snap.Groups)})
}
