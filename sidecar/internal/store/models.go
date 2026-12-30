package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/launcher-sidecar/internal/accesslink"
)

// ----- 实体类型（与 DB schema 对齐，JSON tag 与前端 TS 类型对齐）-----

// App 是一个被托管的启动单元。
type App struct {
	AccessLinks []accesslink.Link `json:"accessLinks"`
	// Run-only launch metadata; never part of persistent configuration or exports.
	TemporaryPort *TemporaryPort    `json:"-"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	EntryScript   string            `json:"entryScript"`
	Cwd           string            `json:"cwd"`
	AdapterType   string            `json:"adapterType"`
	Cmd           string            `json:"cmd"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	Tags          []string          `json:"tags"`
	GroupID       *string           `json:"groupId"`
	PortHints     []int             `json:"portHints"`
	HealthURL     string            `json:"healthUrl"`
	ScriptHash    string            `json:"scriptHash"`
	Confirmed     bool              `json:"confirmed"`
	ConfirmedHash string            `json:"confirmedHash"`
	CreatedAt     string            `json:"createdAt"`
	LastStartedAt *string           `json:"lastStartedAt"`
	LastURL       string            `json:"lastUrl"`
	LastStatus    string            `json:"lastStatus"`
	SortOrder     int               `json:"sortOrder"`
	CardColor     string            `json:"cardColor"`
}

type TemporaryPort struct {
	OriginalPort int    `json:"originalPort"`
	Port         int    `json:"port"`
	Host         string `json:"host"`
}

// Group 分组。
type Group struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Color     string   `json:"color"`
	Order     []string `json:"order"`
	CreatedAt string   `json:"createdAt"`
}

// AppRun 运行实例。
type AppRun struct {
	ID        string  `json:"id"`
	AppID     string  `json:"appId"`
	PID       int     `json:"pid"`
	RootPID   int     `json:"rootPid"`
	Status    string  `json:"status"`
	StartedAt string  `json:"startedAt"`
	StoppedAt *string `json:"stoppedAt"`
	ExitCode  *int    `json:"exitCode"`
}

// LogEntry 一条日志。
type LogEntry struct {
	ID       int64  `json:"id"`
	AppRunID string `json:"appRunId"`
	Ts       string `json:"ts"`
	Stream   string `json:"stream"`
	Level    string `json:"level"`
	Text     string `json:"text"`
}

// PortEntry 端口发现记录。
type PortEntry struct {
	ID         int64  `json:"id"`
	AppRunID   string `json:"appRunId"`
	Port       int    `json:"port"`
	Proto      string `json:"proto"`
	DetectedAt string `json:"detectedAt"`
}

// AppService 项目下的一个服务（对应一个监听端口）。
type AppService struct {
	ID             string `json:"id"`
	AppID          string `json:"appId"`
	AppRunID       string `json:"appRunId"`
	Port           int    `json:"port"`
	URL            string `json:"url"`
	Health         string `json:"health"` // healthy/unhealthy/unknown
	LastChecked    string `json:"lastChecked"`
	DetectedAt     string `json:"detectedAt"`
	Role           string `json:"role"`        // frontend|backend|database|unknown
	RoleSource     string `json:"roleSource"`  // auto|manual
	StatusScope    string `json:"statusScope"` // required|auxiliary; independent of role.
	HealthReason   string `json:"healthReason,omitempty"`
	HealthProbeURL string `json:"healthProbeUrl,omitempty"`
	// Ephemeral browser evidence; never persisted as service health or role.
	WebState  string `json:"webState,omitempty"`
	WebReason string `json:"webReason,omitempty"`
	WebURL    string `json:"webUrl,omitempty"`
}

// AppService 的 role 取值常量。
const (
	RoleFrontend = "frontend"
	RoleBackend  = "backend"
	RoleDatabase = "database"
	RoleUnknown  = "unknown"
)

// AppService 的 role_source 取值。
const (
	RoleSourceAuto   = "auto"
	RoleSourceManual = "manual"
)

// ----- AppService CRUD（多服务模型） -----

const serviceColumns = `id,app_id,app_run_id,port,url,health,last_checked,detected_at,
    role,role_source,status_scope,health_reason,health_probe_url`

// UpsertService 插入或更新一个服务（按 app_run_id + port 去重）。
// ON CONFLICT 不覆盖 role/role_source —— 角色更新走 SetServiceRole/UpdateServiceRoleIfAuto,
// 避免 upsert 把手动标注(manual)抹掉。
func (s *Store) UpsertService(svc *AppService) error {
	return s.withTx(func(tx *sql.Tx) error { return upsertService(tx, svc) })
}

func upsertService(tx *sql.Tx, svc *AppService) error {
	_, err := tx.Exec(`INSERT INTO app_services (`+serviceColumns+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET health=excluded.health, last_checked=excluded.last_checked, url=excluded.url,
		status_scope=excluded.status_scope, health_reason=excluded.health_reason, health_probe_url=excluded.health_probe_url`,
		svc.ID, svc.AppID, svc.AppRunID, svc.Port, svc.URL, svc.Health,
		nullableStringEmpty(svc.LastChecked), svc.DetectedAt,
		strDefault(svc.Role, RoleUnknown), strDefault(svc.RoleSource, RoleSourceAuto),
		strDefault(svc.StatusScope, "required"), svc.HealthReason, svc.HealthProbeURL)
	return err
}

// HasService 检查某 run 下某端口是否已记录。
func (s *Store) HasService(runID string, port int) bool {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM app_services WHERE app_run_id=? AND port=?`, runID, port).Scan(&n)
	return n > 0
}

// RecordDiscoveredService stores the service, port and first eligible URL
// together. A late probe must never outlive its run and become the newest
// address or overwrite the user's manual role on a replacement process.
func (s *Store) RecordDiscoveredService(svc *AppService) (bool, error) {
	var current bool
	err := s.withTx(func(tx *sql.Tx) error {
		err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM app_runs
            WHERE app_id=? AND id=? AND status IN ('starting','running','degraded')
            AND rowid=(SELECT MAX(rowid) FROM app_runs WHERE app_id=?))`,
			svc.AppID, svc.AppRunID, svc.AppID).Scan(&current)
		if err != nil || !current {
			return err
		}
		if err := upsertService(tx, svc); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO ports (app_run_id,port,proto) VALUES (?,?,'tcp')", svc.AppRunID, svc.Port); err != nil {
			return err
		}
		if svc.StatusScope != "auxiliary" && svc.URL != "" {
			_, err = tx.Exec("UPDATE apps SET last_url=? WHERE id=? AND COALESCE(last_url,'')=''", svc.URL, svc.AppID)
		}
		return err
	})
	return current && err == nil, err
}

func (s *Store) UpdateServiceProbe(id, health, lastChecked, reason, probeURL string) error {
	return requireOneRow(s.db.Exec(`UPDATE app_services SET health=?,last_checked=?,health_reason=?,health_probe_url=? WHERE id=?`, health, nullableStringEmpty(lastChecked), reason, probeURL, id))
}

func (s *Store) UpdateServiceStatusScope(id, scope string) error {
	return requireOneRow(s.db.Exec(`UPDATE app_services SET status_scope=? WHERE id=?`, scope, id))
}

// Keep the discovery/retirement log and port history for diagnosis.
func (s *Store) DeleteAuxiliaryService(id string) error {
	_, err := s.db.Exec(`DELETE FROM app_services WHERE id=? AND status_scope='auxiliary'`, id)
	return err
}

const selectService = "SELECT " + serviceColumns + " FROM app_services WHERE "

// ListServicesByApp 返回某项目下所有服务（按端口排序）。
func (s *Store) ListServicesByApp(appID string) ([]*AppService, error) {
	return s.queryServices("app_id=? ORDER BY port", appID)
}

// ListLatestServicesByApp retains one last-known address per port, independently
// of whether the latest attempt reached service discovery.
func (s *Store) ListLatestServicesByApp(appID string) ([]*AppService, error) {
	return s.queryServices(`rowid IN (SELECT MAX(rowid) FROM app_services
        WHERE app_id=? GROUP BY port) ORDER BY port`, appID)
}

// Dashboard reads projects and their port history from one committed snapshot.
// Release the read transaction before doing any runtime checks or serving HTTP.
func (s *Store) Dashboard() ([]*App, map[string][]*AppService, error) {
	tx, err := s.dashboard.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	q := configQueries{tx}
	apps, err := q.ListApps()
	if err != nil {
		return nil, nil, err
	}
	services, err := q.LatestServices()
	return apps, services, err
}

// LatestServices reads the same last-known records for the entire dashboard.
func (s configQueries) LatestServices() (map[string][]*AppService, error) {
	list, err := s.queryServices(`rowid IN (SELECT MAX(rowid) FROM app_services
        GROUP BY app_id,port) ORDER BY app_id,port`)
	if err != nil {
		return nil, err
	}
	byApp := make(map[string][]*AppService)
	for _, svc := range list {
		byApp[svc.AppID] = append(byApp[svc.AppID], svc)
	}
	return byApp, nil
}

// Keep the latest record per port before starting a new run, so a failed restart
// cannot erase addresses or manual roles, while repeated starts stay bounded.
func (s *Store) PruneServiceHistory(appID string) error {
	_, err := s.db.Exec(`DELETE FROM app_services WHERE app_id=? AND rowid NOT IN
		(SELECT MAX(rowid) FROM app_services WHERE app_id=? GROUP BY port)`, appID, appID)
	return err
}

// ListServicesByRun 返回某次运行发现的所有服务。
func (s *Store) ListServicesByRun(runID string) ([]*AppService, error) {
	return s.queryServices("app_run_id=? ORDER BY port", runID)
}

func (s configQueries) queryServices(where string, args ...any) ([]*AppService, error) {
	rows, err := s.conn.Query(selectService+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*AppService
	for rows.Next() {
		svc, err := scanService(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, svc)
	}
	return out, rows.Err()
}

func (s *Store) GetService(id string) (*AppService, error) {
	return scanService(s.db.QueryRow(selectService+"id=?", id))
}

func scanService(row scanner) (*AppService, error) {
	svc := &AppService{}
	var lastChecked sql.NullString
	if err := row.Scan(&svc.ID, &svc.AppID, &svc.AppRunID, &svc.Port, &svc.URL, &svc.Health,
		&lastChecked, &svc.DetectedAt, &svc.Role, &svc.RoleSource, &svc.StatusScope, &svc.HealthReason, &svc.HealthProbeURL); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	svc.LastChecked = lastChecked.String
	return svc, nil
}

// SetServiceRole 手动设置角色:置 role 并锁定 role_source=manual（自动识别不再覆盖）。
func (s *Store) SetServiceRole(id, role string) error {
	_, err := s.db.Exec(`UPDATE app_services SET role=?, role_source=? WHERE id=?`,
		role, RoleSourceManual, id)
	return err
}

// UpdateServiceRoleIfAuto 仅当 role_source='auto' 时更新 role（自动识别升级用）。
// 返回 updated 表示是否实际更新了一行（用于决定是否广播：行被删除/已锁定/值未变时返回 false）。
func (s *Store) UpdateServiceRoleIfAuto(id, role string) (updated bool, err error) {
	res, err := s.db.Exec(`UPDATE app_services SET role=? WHERE id=? AND role_source='auto' AND role<>?`, role, id, role)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ResetServiceRoleToAuto publishes role and source in a single write, only if
// the service still matches what the user selected before the HTTP probe.
func (s *Store) ResetServiceRoleToAuto(previous *AppService, role string) (bool, error) {
	result, err := s.db.Exec(`UPDATE app_services SET role_source='auto',role=?
        WHERE id=? AND app_run_id=? AND role=? AND role_source=?`, role, previous.ID, previous.AppRunID, previous.Role, previous.RoleSource)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// strDefault 空串返回 def（本包私有，不与 api 包的 defaultStr 冲突）。
func strDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// DeleteServicesByApp 删除某项目下所有服务（项目删除/重新启动时清理）。
func (s *Store) DeleteServicesByApp(appID string) error {
	_, err := s.db.Exec(`DELETE FROM app_services WHERE app_id=?`, appID)
	return err
}

// ----- App CRUD -----

// CreateApp 插入一个新 App。
func (s configQueries) CreateApp(a *App) error {
	args, _ := json.Marshal(a.Args)
	env, _ := json.Marshal(a.Env)
	tags, _ := json.Marshal(a.Tags)
	hints := hintsJSON(a.PortHints)
	links, _ := json.Marshal(a.AccessLinks)
	_, err := s.conn.Exec(`INSERT INTO apps
		(id,name,entry_script,cwd,adapter_type,cmd,args_json,env_json,tags_json,group_id,port_hints_json,health_url,script_hash,confirmed,confirmed_hash,last_status,sort_order,card_color,access_links_json)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ID, a.Name, a.EntryScript, a.Cwd, a.AdapterType, a.Cmd, string(args), string(env),
		string(tags), a.GroupID, hints, a.HealthURL, a.ScriptHash, boolInt(a.Confirmed),
		a.ConfirmedHash, a.LastStatus, a.SortOrder, a.CardColor, string(links))
	return err
}

const selectApp = `SELECT id,name,entry_script,cwd,adapter_type,cmd,args_json,env_json,tags_json,
		group_id,port_hints_json,health_url,script_hash,confirmed,confirmed_hash,created_at,
		last_started_at,last_url,last_status,sort_order,card_color,access_links_json FROM apps`

// GetApp 按 ID 查询。
func (s configQueries) GetApp(id string) (*App, error) {
	row := s.conn.QueryRow(selectApp+` WHERE id=?`, id)
	return scanApp(row)
}

// ListApps 返回全部 App，按 sort_order, name 排序。
func (s configQueries) ListApps() ([]*App, error) {
	rows, err := s.conn.Query(selectApp + ` ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateApp 只更新配置，保留运行中的状态、时间和地址。
func (s configQueries) UpdateApp(a *App) error {
	args, _ := json.Marshal(a.Args)
	env, _ := json.Marshal(a.Env)
	tags, _ := json.Marshal(a.Tags)
	hints := hintsJSON(a.PortHints)
	links, _ := json.Marshal(a.AccessLinks)
	return requireOneRow(s.conn.Exec(`UPDATE apps SET name=?,entry_script=?,cwd=?,adapter_type=?,cmd=?,args_json=?,env_json=?,
		tags_json=?,group_id=?,port_hints_json=?,health_url=?,script_hash=?,confirmed=?,confirmed_hash=?,
		sort_order=?,card_color=?,access_links_json=? WHERE id=?`,
		a.Name, a.EntryScript, a.Cwd, a.AdapterType, a.Cmd, string(args), string(env), string(tags),
		a.GroupID, hints, a.HealthURL, a.ScriptHash, boolInt(a.Confirmed), a.ConfirmedHash,
		a.SortOrder, a.CardColor, string(links), a.ID))
}

// ReorderApps 按 ids 的先后顺序原子更新 sort_order。
// 任一 ID 不存在或重复时整笔回滚，避免前端与数据库出现半套顺序。
func (s *Store) ReorderApps(ids []string) error {
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			return fmt.Errorf("app id cannot be empty")
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("duplicate app id in order: %s", id)
		}
		seen[id] = struct{}{}
	}

	return s.withTx(func(tx *sql.Tx) error {
		stmt, err := tx.Prepare(`UPDATE apps SET sort_order=? WHERE id=?`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for order, id := range ids {
			res, err := stmt.Exec(order, id)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("app not found while reordering: %s", id)
			}
		}
		return nil
	})
}

// ResetRuntimeState 清除上次 sidecar 的运行态缓存；端口不等于项目身份，不能据此恢复。
func (s *Store) ResetRuntimeState() (int64, error) {
	var changed int64
	err := s.withTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE apps SET last_status='stopped' WHERE last_status <> 'stopped'`)
		if err != nil {
			return err
		}
		if changed, err = res.RowsAffected(); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE app_services SET health='unknown', last_checked=NULL, health_reason='',health_probe_url='' WHERE health <> 'unknown' OR last_checked IS NOT NULL OR health_reason<>'' OR health_probe_url<>''`)
		return err
	})
	if err != nil {
		return 0, err
	}
	return changed, nil
}

var ErrReleaseActive = fmt.Errorf("项目正在构建或发布，请等待任务结束后再移除")

const activeReleaseSQL = "SELECT 1 FROM release_runs WHERE app_id=? AND status IN ('queued','running')"

func (s *Store) CheckRemovable(id string) error {
	var busy bool
	if err := s.db.QueryRow("SELECT EXISTS("+activeReleaseSQL+")", id).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrReleaseActive
	}
	return nil
}

// A task may have started while stopping the app. Recheck inside the DELETE
// so cascading foreign keys cannot erase a live release and its checkpoints.
func (s *Store) DeleteApp(id string) error {
	result, err := s.db.Exec("DELETE FROM apps WHERE id=? AND NOT EXISTS("+activeReleaseSQL+")", id, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 0 {
		return err
	}
	// The task may have completed since DELETE. Never hide a surviving project.
	if a, err := s.GetApp(id); err != nil || a == nil {
		return err
	}
	return ErrReleaseActive
}

// ----- AppRun -----

func (s *Store) CreateRun(r *AppRun) error {
	return s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO app_runs (id,app_id,pid,root_pid,status,started_at) VALUES (?,?,?,?,?,?)`,
			r.ID, r.AppID, r.PID, r.RootPID, r.Status, r.StartedAt); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE apps SET last_started_at=?, last_status=? WHERE id=?", r.StartedAt, r.Status, r.AppID)
		return err
	})
}

// RecordRunStatus updates the session and the dashboard cache atomically.
// An old session may finish after a new one was created in the same second.
func (s *Store) RecordRunStatus(appID, id, status string, exitCode *int) error {
	var stopped *string
	if status == "stopped" || status == "failed" {
		now := time.Now().UTC().Format(time.RFC3339)
		stopped = &now
	}
	return s.withTx(func(tx *sql.Tx) error {
		if err := requireOneRow(tx.Exec(`UPDATE app_runs SET status=?, stopped_at=COALESCE(?,stopped_at), exit_code=? WHERE id=? AND app_id=?`,
			status, stopped, exitCode, id, appID)); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE apps SET last_status=? WHERE id=? AND ?=(
           SELECT id FROM app_runs WHERE app_id=? ORDER BY rowid DESC LIMIT 1)`, status, appID, id, appID)
		return err
	})
}

// UpdateRunPID 在进程创建后回填 pid/root_pid（CreateRun 时可能尚未拿到 PID）。
func (s *Store) UpdateRunPID(id string, pid, rootPID int) error {
	return requireOneRow(s.db.Exec(`UPDATE app_runs SET pid=?, root_pid=? WHERE id=?`, pid, rootPID, id))
}

func (s *Store) GetLatestRun(appID string) (*AppRun, error) {
	row := s.db.QueryRow(`SELECT id,app_id,pid,root_pid,status,started_at,stopped_at,exit_code
		FROM app_runs WHERE app_id=? ORDER BY rowid DESC LIMIT 1`, appID)
	r := &AppRun{}
	var stopped sql.NullString
	var exitCode sql.NullInt64
	if err := row.Scan(&r.ID, &r.AppID, &r.PID, &r.RootPID, &r.Status, &r.StartedAt, &stopped, &exitCode); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if stopped.Valid {
		r.StoppedAt = &stopped.String
	}
	if exitCode.Valid {
		v := int(exitCode.Int64)
		r.ExitCode = &v
	}
	return r, nil
}

// ----- Ports -----

func (s *Store) ListPorts(runID string) ([]*PortEntry, error) {
	rows, err := s.db.Query(`SELECT id,app_run_id,port,proto,detected_at FROM ports WHERE app_run_id=? ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*PortEntry
	for rows.Next() {
		p := &PortEntry{}
		if err := rows.Scan(&p.ID, &p.AppRunID, &p.Port, &p.Proto, &p.DetectedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ----- Group -----

const insertGroup = "INSERT INTO groups (id,name,color,order_json) VALUES (?,?,?,?)"

func (s configQueries) CreateGroup(g *Group) error {
	order, _ := json.Marshal(g.Order)
	_, err := s.conn.Exec(insertGroup,
		g.ID, g.Name, g.Color, string(order))
	return err
}

func (s configQueries) ListGroups() ([]*Group, error) {
	rows, err := s.conn.Query(`SELECT id,name,color,order_json,created_at FROM groups ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Group
	for rows.Next() {
		g := &Group{}
		var orderJSON string
		if err := rows.Scan(&g.ID, &g.Name, &g.Color, &orderJSON, &g.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(orderJSON), &g.Order)
		if g.Order == nil {
			g.Order = []string{}
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s configQueries) UpdateGroup(g *Group) error {
	order, _ := json.Marshal(g.Order)
	_, err := s.conn.Exec(`UPDATE groups SET name=?,color=?,order_json=? WHERE id=?`,
		g.Name, g.Color, string(order), g.ID)
	return err
}

func (s *Store) DeleteGroup(id string) error {
	// 先解除 App 引用，再删除
	return s.withTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE apps SET group_id=NULL WHERE group_id=?", id); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM groups WHERE id=?", id)
		return err
	})
}

// ----- Settings -----

func (s *Store) GetSetting(key, def string) string {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if err != nil {
		return def
	}
	return v
}

func (s configQueries) SetSetting(key, value string) error {
	_, err := s.conn.Exec(`INSERT INTO settings (key,value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s configQueries) AllSettings() (map[string]string, error) {
	rows, err := s.conn.Query(`SELECT key,value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, rows.Err()
}

// ----- helpers -----

type scanner interface {
	Scan(dest ...any) error
}

func scanApp(sc scanner) (*App, error) {
	a := &App{}
	var argsJSON, envJSON, tagsJSON, hintsJSON, linksJSON string
	var groupID, lastStarted sql.NullString
	var lastURL sql.NullString
	var confirmed int
	if err := sc.Scan(&a.ID, &a.Name, &a.EntryScript, &a.Cwd, &a.AdapterType, &a.Cmd,
		&argsJSON, &envJSON, &tagsJSON, &groupID, &hintsJSON, &a.HealthURL, &a.ScriptHash,
		&confirmed, &a.ConfirmedHash, &a.CreatedAt, &lastStarted, &lastURL, &a.LastStatus, &a.SortOrder, &a.CardColor, &linksJSON); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	_ = json.Unmarshal([]byte(linksJSON), &a.AccessLinks)
	if a.AccessLinks == nil {
		a.AccessLinks = []accesslink.Link{}
	}
	_ = json.Unmarshal([]byte(argsJSON), &a.Args)
	_ = json.Unmarshal([]byte(envJSON), &a.Env)
	_ = json.Unmarshal([]byte(tagsJSON), &a.Tags)
	_ = json.Unmarshal([]byte(hintsJSON), &a.PortHints)
	if a.Args == nil {
		a.Args = []string{}
	}
	if a.Env == nil {
		a.Env = map[string]string{}
	}
	if a.Tags == nil {
		a.Tags = []string{}
	}
	if a.PortHints == nil {
		a.PortHints = []int{}
	}
	if groupID.Valid {
		g := groupID.String
		a.GroupID = &g
	}
	if lastStarted.Valid {
		s := lastStarted.String
		a.LastStartedAt = &s
	}
	if lastURL.Valid {
		a.LastURL = lastURL.String
	}
	a.Confirmed = confirmed != 0
	return a, nil
}

func hintsJSON(hints []int) string {
	if len(hints) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(hints)
	return string(b)
}

func nullableStringEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
