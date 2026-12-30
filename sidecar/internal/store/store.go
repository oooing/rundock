// Package store 提供 SQLite 持久化层。
// sidecar 启动时打开数据库并执行 migrations，之后所有读写都通过 Store 进行。
package store

import (
	"database/sql"
	"embed"
	"errors"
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
	configQueries
	db        *sql.DB
	dashboard *sql.DB
	dataDir   string
}

// DataDir is shared with the desktop's durable update transaction.
func (s *Store) DataDir() string { return s.dataDir }

// Open 打开指定路径的 SQLite 数据库并执行 migrations。
// Open 会自动创建父目录。busyTimeout 防止并发写时立即失败。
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

	// 所有变更都使用同一条写连接，避免多个写入方争用锁。
	db.SetMaxOpenConns(1)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	absPath, _ := filepath.Abs(dbPath)
	s := &Store{configQueries: configQueries{db}, db: db, dataDir: filepath.Dir(absPath)}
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
	s.dashboard = openDashboardReader(dbPath, db)
	return s, nil
}

// A busy log writer should not block the project list. Only use a second
// connection for file-backed WAL databases. Keep single-connection behavior
// when read-only WAL access is unavailable or the DB is in memory.
func openDashboardReader(path string, fallback *sql.DB) *sql.DB {
	reader, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)", path))
	if err != nil {
		return fallback
	}
	reader.SetMaxOpenConns(1)
	var mode string
	if err := reader.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		reader.Close()
		return fallback
	}
	return reader
}

// DB 暴露底层 *sql.DB 供需要自定义查询的模块使用。
func (s *Store) DB() *sql.DB { return s.db }

// Close 关闭数据库。
func (s *Store) Close() error {
	if s.dashboard == s.db {
		return s.db.Close()
	}
	return errors.Join(s.dashboard.Close(), s.db.Close())
}

func requireOneRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return sql.ErrNoRows
	}
	return err
}

// All statements in write must use tx. The store shares a single writer.
func (s *Store) withTx(write func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := write(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ALTER TABLE ADD COLUMN is not idempotent. Only add missing columns using
// static table and column names. Keep the order of the historical migrations.
func (s *Store) ensureSchema() error {
	upgrades := []struct {
		table   string
		columns map[string]string
	}{
		{"app_services", map[string]string{
			"role":             "TEXT NOT NULL DEFAULT 'unknown'",
			"role_source":      "TEXT NOT NULL DEFAULT 'auto'",
			"status_scope":     "TEXT NOT NULL DEFAULT 'required'",
			"health_reason":    "TEXT NOT NULL DEFAULT ''",
			"health_probe_url": "TEXT NOT NULL DEFAULT ''",
		}},
		{"apps", map[string]string{
			"card_color":        "TEXT NOT NULL DEFAULT ''",
			"access_links_json": "TEXT NOT NULL DEFAULT '[]'",
		}},
		{"release_profiles", map[string]string{
			"create_tag":   "INTEGER NOT NULL DEFAULT 1",
			"version_mode": "TEXT NOT NULL DEFAULT 'auto'",
			"build_mode":   "TEXT NOT NULL DEFAULT 'github'",
			"sync_policy":  "TEXT NOT NULL DEFAULT 'auto'",
		}},
		{"release_runs", map[string]string{
			"create_tag":            "INTEGER NOT NULL DEFAULT 1",
			"selected_targets_json": "TEXT NOT NULL DEFAULT '[]'",
			"execution_plan_json":   "TEXT NOT NULL DEFAULT '[]'",
		}},
		{"release_target_runs", map[string]string{
			"check_done":   "INTEGER NOT NULL DEFAULT 0",
			"build_done":   "INTEGER NOT NULL DEFAULT 0",
			"package_done": "INTEGER NOT NULL DEFAULT 0",
			"publish_done": "INTEGER NOT NULL DEFAULT 0",
			"deploy_done":  "INTEGER NOT NULL DEFAULT 0",
		}},
	}
	for _, upgrade := range upgrades {
		cols, err := s.tableColumns(upgrade.table)
		if err != nil {
			return err
		}
		for name, definition := range upgrade.columns {
			if cols[strings.ToUpper(name)] {
				continue
			}
			if _, err = s.db.Exec("ALTER TABLE " + upgrade.table + " ADD COLUMN " + name + " " + definition); err != nil {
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
	 WHERE json_extract(execution_plan_json,'$.intent')='build-only';
    CREATE INDEX IF NOT EXISTS idx_release_runs_candidate
      ON release_runs(app_id,json_extract(execution_plan_json,'$.candidateId'),created_at)
    `)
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
