package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Read the desktop's durable intent rather than infer recovery from a process's
// status. Queued projects and processes that are not ready yet must stay locked.
type projectUpdateRecovery struct {
	Pending bool   `json:"pending"`
	Message string `json:"message"`
}

func (s *Server) updateRecovery(id string) *projectUpdateRecovery {
	path := filepath.Join(s.Store.DataDir(), "desktop-update.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	var record struct {
		Phase     string          `json:"phase"`
		Remaining []updateProject `json:"remaining"`
		Failures  []string        `json:"failures"`
		Error     string          `json:"error"`
	}
	if err != nil || json.Unmarshal(data, &record) != nil {
		return &projectUpdateRecovery{Pending: true, Message: "暂时无法读取恢复进度，正在等待确认"}
	}
	if record.Phase != "installing" && record.Phase != "restoring" && record.Phase != "finished" {
		return nil
	}
	for _, project := range record.Remaining {
		if id != "" && project.ID != id {
			continue
		}
		if record.Phase != "finished" {
			return &projectUpdateRecovery{Pending: true, Message: "更新后自动恢复中，确认结果后即可操作"}
		}
		// A later manual attempt has its own status and diagnostics. Do not keep
		// presenting the previous automatic attempt as this run's failure.
		if rt, ok := s.Manager.Registry.Get(project.ID); ok {
			if info, err := os.Stat(path); err == nil && rt.StartedAt.After(info.ModTime()) {
				return nil
			}
		}
		message := record.Error
		for _, failure := range record.Failures {
			if strings.HasPrefix(failure, project.Name+"：") {
				message = strings.TrimPrefix(failure, project.Name+"：")
				break
			}
		}
		if message == "" {
			message = "自动恢复未完成，请查看日志后重试"
		}
		return &projectUpdateRecovery{Message: message}
	}
	return nil
}

// Call while holding startupMu, including for confirmations opened before the
// update started. The desktop restore endpoint intentionally bypasses this guard.
func (s *Server) rejectUpdateRecovery(w http.ResponseWriter, id string) bool {
	if recovery := s.updateRecovery(id); recovery != nil && recovery.Pending {
		writeError(w, http.StatusConflict, recovery.Message)
		return true
	}
	return false
}
