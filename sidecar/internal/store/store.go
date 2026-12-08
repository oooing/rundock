// Package store 提供 SQLite 持久化层。
// sidecar 启动时打开数据库并执行 migrations，之后所有读写都通过 Store 进行。
package store

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Store 包装 *sql.DB，提供类型化的数据访问。
type Store struct {
	db      *sql.DB
	dataDir string
}

// Open 打开指定路径的 SQLite 数据库并执行 migrations。
// Open 会自动创建父目录。busyTimeout 防止并发写时立即失败。
// DataDir is shared with the desktop's durable update transaction.
func (s *Store) DataDir() string { return s.dataDir }

func Open(dbPath string) (*Store, error) {
	// 确保父目录存在
	if dir := filepath.Dir(dbPath); dir != "" {
		_ = mkdirAll(dir)
	}

	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// SQLite 单写多读，连接池调小避免锁竞争报错
	db.SetMaxOpenConns(1)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	absPath, _ := filepath.Abs(dbPath)
	s := &Store{db: db, dataDir: filepath.Dir(absPath)}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err := s.ensureSchema(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ensure schema: %w", err)
	}
	if err := s.ensureDerivedIndexes(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ensure indexes: %w", err)
	}
	return s, nil
}

// DB 暴露底层 *sql.DB 供需要自定义查询的模块使用。
func (s *Store) DB() *sql.DB { return s.db }

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// ensureSchema 处理 ALTER TABLE ADD COLUMN 的非幂等列(role/role_source、apps.card_color)。
// SQLite 的 ADD COLUMN 列已存在时报 "duplicate column name",不像 CREATE IF NOT EXISTS 那样可重复执行,
// 故用 PRAGMA table_info 先检测列是否已存在,缺哪列补哪列。每次 Open 调用一次,安全。
func (s *Store) ensureSchema() error {
	cols, err := s.tableColumns("app_services")
	if err != nil {
		return err
	}
	wanted := map[string]string{
		"role":             "TEXT NOT NULL DEFAULT 'unknown'",
		"role_source":      "TEXT NOT NULL DEFAULT 'auto'",
		"status_scope":     "TEXT NOT NULL DEFAULT 'required'",
		"health_reason":    "TEXT NOT NULL DEFAULT ''",
		"health_probe_url": "TEXT NOT NULL DEFAULT ''",
	}
	for col, def := range wanted {
		if !cols[strings.ToUpper(col)] {
			if _, err := s.db.Exec("ALTER TABLE app_services ADD COLUMN " + col + " " + def); err != nil {
				return err
			}
		}
	}

	// apps.card_color：旧库升级补列
	appCols, err := s.tableColumns("apps")
	if err != nil {
		return err
	}
	if !appCols["CARD_COLOR"] {
		if _, err := s.db.Exec("ALTER TABLE apps ADD COLUMN card_color TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}

	if !appCols["ACCESS_LINKS_JSON"] {
		if _, err := s.db.Exec("ALTER TABLE apps ADD COLUMN access_links_json TEXT NOT NULL DEFAULT '[]'"); err != nil {
			return err
		}
	}

	// v2 发布编排：旧的 003_releases 表需要补充 Tag 偏好和目标快照。
	profileCols, err := s.tableColumns("release_profiles")
	if err != nil {
		return err
	}
	profileWanted := map[string]string{
		"create_tag":   "INTEGER NOT NULL DEFAULT 1",
		"version_mode": "TEXT NOT NULL DEFAULT 'auto'",
		"build_mode":   "TEXT NOT NULL DEFAULT 'github'",
		"sync_policy":  "TEXT NOT NULL DEFAULT 'auto'",
	}
	for col, def := range profileWanted {
		if !profileCols[strings.ToUpper(col)] {
			if _, err := s.db.Exec("ALTER TABLE release_profiles ADD COLUMN " + col + " " + def); err != nil {
				return err
			}
		}
	}

	runCols, err := s.tableColumns("release_runs")
	if err != nil {
		return err
	}
	runWanted := map[string]string{
		"create_tag":            "INTEGER NOT NULL DEFAULT 1",
		"selected_targets_json": "TEXT NOT NULL DEFAULT '[]'",
		"execution_plan_json":   "TEXT NOT NULL DEFAULT '[]'",
	}
	for col, def := range runWanted {
		if !runCols[strings.ToUpper(col)] {
			if _, err := s.db.Exec("ALTER TABLE release_runs ADD COLUMN " + col + " " + def); err != nil {
				return err
			}
		}
	}

	// 004_release_targets.sql 在开发期增加过断点续跑字段；已经创建过旧表的
	// v2 数据库也必须补齐这些列，CREATE TABLE IF NOT EXISTS 不会修改现有表。
	targetRunCols, err := s.tableColumns("release_target_runs")
	if err != nil {
		return err
	}
	targetRunWanted := map[string]string{
		"check_done":   "INTEGER NOT NULL DEFAULT 0",
		"build_done":   "INTEGER NOT NULL DEFAULT 0",
		"package_done": "INTEGER NOT NULL DEFAULT 0",
		"publish_done": "INTEGER NOT NULL DEFAULT 0",
		"deploy_done":  "INTEGER NOT NULL DEFAULT 0",
	}
	for col, def := range targetRunWanted {
		if !targetRunCols[strings.ToUpper(col)] {
			if _, err := s.db.Exec("ALTER TABLE release_target_runs ADD COLUMN " + col + " " + def); err != nil {
				return err
			}
		}
	}
	return nil
}

// tableColumns 返回某表已有的列名集合(键已大写,便于大小写不敏感比较)。
func (s *Store) tableColumns(table string) (map[string]bool, error) {
	rows, err := s.db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToUpper(name)] = true
	}
	return cols, rows.Err()
}

// Derived indexes may reference columns added by ensureSchema on an old table.
// Keep them after column evolution: CREATE TABLE IF NOT EXISTS cannot upgrade
// existing tables. See docs/adr/2026-10-04-schema-upgrade-order.md.
func (s *Store) ensureDerivedIndexes() error {
	// A lost response must not execute the same local build twice after restart.
	_, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_local_build_request
	 ON release_runs(app_id,json_extract(execution_plan_json,'$.localBuildRequestId'))
	 WHERE json_extract(execution_plan_json,'$.intent')='build-only'`)
	return err
}

// migrate 按文件名顺序执行 migrations/*.sql。
// 采用简单的"一次性执行"策略：所有脚本都是幂等的（CREATE IF NOT EXISTS / INSERT OR IGNORE），
// 因此重复执行安全。后续如需 schema 演进可引入 schema_version 表。
func (s *Store) migrate() error {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		content, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		if _, err := s.db.Exec(string(content)); err != nil {
			return fmt.Errorf("exec migration %s: %w", name, err)
		}
	}
	return nil
}
