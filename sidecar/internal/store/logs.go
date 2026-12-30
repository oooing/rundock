package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

const insertLog = "INSERT INTO logs (app_run_id,stream,level,text) VALUES (?,?,?,?)"

func (s *Store) InsertLog(runID, stream, level, text string) (int64, error) {
	result, err := s.db.Exec(insertLog, runID, stream, level, text)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// InsertLogs amortizes the SQLite commit over a bounded terminal read.
// Assigned IDs only become publishable after the transaction commits.
func (s *Store) InsertLogs(runID string, entries []LogEntry) error {
	if len(entries) == 0 {
		return nil
	}
	if len(entries) == 1 {
		entry := &entries[0]
		id, err := s.InsertLog(runID, entry.Stream, entry.Level, entry.Text)
		entry.ID = id
		return err
	}
	return s.withTx(func(tx *sql.Tx) error {
		stmt, err := tx.Prepare(insertLog)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for i := range entries {
			entry := &entries[i]
			result, err := stmt.Exec(runID, entry.Stream, entry.Level, entry.Text)
			if err != nil {
				return err
			}
			entry.ID, err = result.LastInsertId()
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func matchesLog(text, keyword string) bool {
	return keyword == "" || strings.Contains(strings.ToLower(text), keyword)
}

func readLogRows(rows *sql.Rows, keyword string, limit int) ([]*LogEntry, error) {
	defer rows.Close()
	var entries []*LogEntry
	for len(entries) < limit && rows.Next() {
		e := &LogEntry{}
		if err := rows.Scan(&e.ID, &e.AppRunID, &e.Ts, &e.Stream, &e.Level, &e.Text); err != nil {
			return nil, err
		}
		if matchesLog(e.Text, keyword) {
			entries = append(entries, e)
		}
	}
	return entries, rows.Err()
}

// RecentLogs opens on the tail. Positive cursors keep forward polling semantics.
func (s *Store) RecentLogs(runID string, sinceID int64, limit int) ([]*LogEntry, error) {
	return s.LogPage(runID, "", sinceID, 0, limit)
}

// SearchLogs is consumed newest first by recovery and service detection.
func (s *Store) SearchLogs(runID, keyword string, limit int) ([]*LogEntry, error) {
	logs, err := s.LogPage(runID, keyword, 0, 0, limit)
	slices.Reverse(logs)
	return logs, err
}

// LogPage returns entries in display order. The first hot match bounds the
// archive query, so moving a block between the reads cannot duplicate a row.
func (s *Store) LogPage(runID, keyword string, since, before int64, limit int) ([]*LogEntry, error) {
	if limit <= 0 {
		return nil, nil
	}
	if before <= 0 {
		before = 1<<63 - 1
	}
	query := `SELECT id,app_run_id,ts,stream,level,text FROM logs
		WHERE app_run_id=? AND id>? AND id<?`
	// SQLite lower() only handles ASCII. Use the same Unicode comparison
	// before and after archiving. Numeric port lookups stay in SQLite.
	keyword = strings.ToLower(keyword)
	args := []any{runID, since, before}
	if keyword != "" && strings.Trim(keyword, "0123456789") == "" {
		query += " AND instr(text,?)>0"
		args = append(args, keyword)
	}
	if since > 0 {
		query += " ORDER BY id"
	} else {
		query += " ORDER BY id DESC"
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	hot, err := readLogRows(rows, keyword, limit)
	if err != nil {
		return nil, err
	}
	if since <= 0 {
		slices.Reverse(hot)
		if len(hot) == limit {
			return hot, nil
		}
	}
	if len(hot) > 0 {
		before = hot[0].ID
	}
	need := limit
	if since <= 0 {
		need -= len(hot)
	}
	previous, err := s.archivedLogs(runID, keyword, since, before, need)
	if err != nil {
		return nil, err
	}
	return append(previous, hot[:min(len(hot), limit-len(previous))]...), nil
}

// A block has at most 256 rows and roughly 1 MiB of text. Leave the newest
// rows in the original table for fast lookups and compatibility. No historical
// run is backfilled. A failed archive transaction always leaves the source.
const LogBlockSize = 256
const maxArchiveBytes = 8 << 20

func (s *Store) ArchiveLogs(runID string, keep int) (int, error) {
	if keep < 1 {
		return 0, nil
	}
	rows, err := s.db.Query(`SELECT id,app_run_id,ts,stream,level,text FROM logs
		WHERE app_run_id=? AND id<(SELECT id FROM logs WHERE app_run_id=? ORDER BY id DESC LIMIT 1 OFFSET ?)
		ORDER BY id LIMIT ?`, runID, runID, keep-1, LogBlockSize)
	if err != nil {
		return 0, err
	}
	entries, err := readLogRows(rows, "", LogBlockSize)
	if err != nil || len(entries) == 0 {
		return 0, err
	}
	size := 0
	for i, e := range entries {
		size += len(e.Text)
		if size > 1<<20 && i > 0 {
			entries = entries[:i]
			break
		}
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return 0, err
	}
	if len(data) > maxArchiveBytes {
		return 0, fmt.Errorf("log block too large to archive")
	}
	var out bytes.Buffer
	zw, err := gzip.NewWriterLevel(&out, gzip.BestSpeed)
	if err != nil {
		return 0, err
	}
	if _, err = zw.Write(data); err != nil {
		return 0, err
	}
	if err = zw.Close(); err != nil {
		return 0, err
	}

	// Encode outside the write lock. IDs are immutable and never reused.
	first, last := entries[0].ID, entries[len(entries)-1].ID
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO log_archive (app_run_id,first_id,last_id,entries) VALUES(?,?,?,?)", runID, first, last, out.Bytes()); err != nil {
		return 0, err
	}
	result, err := tx.Exec("DELETE FROM logs WHERE app_run_id=? AND id BETWEEN ? AND ?", runID, first, last)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err != nil || n != int64(len(entries)) {
		return 0, fmt.Errorf("log rows changed during archiving")
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return len(entries), nil
}

func decodeLogBlock(blob []byte) ([]*LogEntry, error) {
	zr, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	data, err := io.ReadAll(io.LimitReader(zr, maxArchiveBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxArchiveBytes {
		return nil, fmt.Errorf("invalid log block length")
	}
	var entries []*LogEntry
	if err = json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func (s *Store) archivedLogs(runID, keyword string, since, before int64, limit int) ([]*LogEntry, error) {
	// Release the single DB connection between blocks for other projects.
	query := "SELECT first_id,last_id,entries FROM log_archive WHERE app_run_id=? AND last_id>? AND first_id<? AND last_id<=?"
	if since > 0 {
		query += " ORDER BY last_id LIMIT 1"
	} else {
		query += " ORDER BY last_id DESC LIMIT 1"
	}
	lower, upper := since, before
	// Retain a block spanning the cursor on the first seek. Later reverse
	// seeks use the primary key instead of rescanning all newer blocks.
	var maxLast int64 = 1<<63 - 1
	var out []*LogEntry
	for len(out) < limit && lower < upper {
		var first, last int64
		var encoded []byte
		err := s.db.QueryRow(query, runID, lower, upper, maxLast).Scan(&first, &last, &encoded)
		if err == sql.ErrNoRows {
			break
		}
		if err != nil {
			return nil, err
		}
		if first > last || last <= lower || first >= upper {
			return nil, fmt.Errorf("invalid log archive range")
		}
		entries, err := decodeLogBlock(encoded)
		if err != nil {
			return nil, err
		}
		if since > 0 {
			lower = last
		} else {
			upper = first
			maxLast = first - 1
			slices.Reverse(entries)
		}
		for _, e := range entries {
			if e == nil || e.AppRunID != runID || e.ID < first || e.ID > last {
				return nil, fmt.Errorf("invalid archived log")
			}
			if e.ID > since && e.ID < before && matchesLog(e.Text, keyword) {
				out = append(out, e)
				if len(out) == limit {
					break
				}
			}
		}
	}
	if since <= 0 {
		slices.Reverse(out)
	}
	return out, nil
}
