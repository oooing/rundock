package api

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/launcher-sidecar/internal/store"
)

// Read the desktop's durable intent rather than infer recovery from a process's
// status. Queued projects and processes that are not ready yet must stay locked.
type projectUpdateRecovery struct {
	Pending bool   `json:"pending"`
	Message string `json:"message"`
}

type recoverySnapshot struct {
	projects   map[string]*projectUpdateRecovery
	locked     *projectUpdateRecovery
	finishedAt time.Time
}

func (s *Server) updateRecovery(id string) *projectUpdateRecovery {
	return s.readUpdateRecovery().forApp(s, &store.App{ID: id})
}

func (r recoverySnapshot) forApp(s *Server, a *store.App) *projectUpdateRecovery {
	if a.ID == "" || r.projects == nil {
		return r.locked
	}
	result := r.projects[a.ID]
	if result == nil || result.Pending || r.finishedAt.IsZero() {
		return result
	}
	// A later manual run owns its own result, including after a clean exit.
	if a.LastStartedAt != nil {
		if started, err := time.Parse(time.RFC3339Nano, *a.LastStartedAt); err == nil && started.After(r.finishedAt) {
			return nil
		}
	}
	if rt, ok := s.Manager.Registry.Get(a.ID); ok && rt.StartedAt.After(r.finishedAt) {
		return nil
	}
	return result
}

// One read per snapshot. Use the same file handle for its data and timestamp:
// the desktop atomically replaces the journal as it advances the queue.
func (s *Server) readUpdateRecovery() recoverySnapshot {
	file, err := os.Open(filepath.Join(s.Store.DataDir(), "desktop-update.json"))
	if os.IsNotExist(err) {
		return recoverySnapshot{}
	}
	unknown := recoverySnapshot{locked: &projectUpdateRecovery{Pending: true, Message: "暂时无法读取恢复进度，正在等待确认"}}
	if err != nil {
		return unknown
	}
	defer file.Close()
	var record struct {
		Phase     string          `json:"phase"`
		Remaining []updateProject `json:"remaining"`
		Failures  []string        `json:"failures"`
		Error     string          `json:"error"`
	}
	data, err := io.ReadAll(file)
	if err != nil || json.Unmarshal(data, &record) != nil || record.Phase == "" {
		return unknown
	}
	switch record.Phase {
	case "staged", "staging", "scheduled":
		return recoverySnapshot{}
	case "installing", "restoring":
		if record.Remaining == nil {
			return unknown
		}
	case "finished":
	default:
		return unknown
	}
	if len(record.Remaining) == 0 {
		return recoverySnapshot{}
	}
	result := recoverySnapshot{projects: make(map[string]*projectUpdateRecovery, len(record.Remaining))}
	if record.Phase != "finished" {
		result.locked = &projectUpdateRecovery{Pending: true, Message: "更新后自动恢复中，确认结果后即可操作"}
		for _, project := range record.Remaining {
			if project.ID == "" {
				return unknown
			}
			result.projects[project.ID] = result.locked
		}
		return result
	}

	if info, err := file.Stat(); err == nil {
		result.finishedAt = info.ModTime()
	}
	// Legacy journals store only "name：error". Never borrow a message
	// from another project when names collide or contain the delimiter.
	names := make(map[string]int)
	for _, project := range record.Remaining {
		names[project.Name]++
	}
	messages := make(map[string]string)
	for _, failure := range record.Failures {
		if name, detail, ok := strings.Cut(failure, "："); ok && names[name] == 1 {
			messages[name] = detail
		}
	}
	for _, project := range record.Remaining {
		message := messages[project.Name]
		if message == "" {
			message = record.Error
		}
		if message == "" {
			message = "自动恢复未完成，请查看日志后重试"
		}
		result.projects[project.ID] = &projectUpdateRecovery{Message: message}
	}
	return result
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
