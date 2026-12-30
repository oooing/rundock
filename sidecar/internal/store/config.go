package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// The same queries serve the normal API and a consistent import/export.
type configQueries struct {
	conn interface {
		Exec(string, ...any) (sql.Result, error)
		Query(string, ...any) (*sql.Rows, error)
		QueryRow(string, ...any) *sql.Row
	}
}

type ConfigSnapshot struct {
	ExportedAt      string            `json:"exportedAt"`
	Apps            []*App            `json:"apps"`
	Groups          []*Group          `json:"groups"`
	Settings        map[string]string `json:"settings"`
	ReleaseProfiles []*ReleaseProfile `json:"releaseProfiles"`
}

func (s *Store) ExportConfig() (*ConfigSnapshot, error) {
	var snap ConfigSnapshot
	err := s.withTx(func(tx *sql.Tx) error {
		q := configQueries{tx}
		snap.ExportedAt = time.Now().UTC().Format(time.RFC3339)
		var err error
		if snap.Apps, err = q.ListApps(); err != nil {
			return err
		}
		if snap.Groups, err = q.ListGroups(); err != nil {
			return err
		}
		if snap.Settings, err = q.AllSettings(); err != nil {
			return err
		}
		if snap.ReleaseProfiles, err = q.ListReleaseProfiles(); err != nil {
			return err
		}
		if snap.Apps == nil {
			snap.Apps = []*App{}
		}
		if snap.Groups == nil {
			snap.Groups = []*Group{}
		}
		if snap.ReleaseProfiles == nil {
			snap.ReleaseProfiles = []*ReleaseProfile{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

func (q configQueries) saveSettings(values map[string]string) error {
	for k, v := range values {
		if err := q.SetSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpdateSettings(values map[string]string) error {
	return s.withTx(func(tx *sql.Tx) error { return (configQueries{tx}).saveSettings(values) })
}

// Merge by id, without REPLACE (which would cascade to release history).
// A backup describes configuration, never process identity or live status.
func (s *Store) MergeConfig(snap *ConfigSnapshot) error {
	return s.withTx(func(tx *sql.Tx) error {
		q := configQueries{tx}
		for _, g := range snap.Groups {
			if g == nil || g.ID == "" {
				return fmt.Errorf("分组缺少 ID")
			}
			order, _ := json.Marshal(g.Order)
			if _, err := tx.Exec(insertGroup+` ON CONFLICT(id) DO UPDATE SET
                name=excluded.name,color=excluded.color,order_json=excluded.order_json`, g.ID, g.Name, g.Color, string(order)); err != nil {
				return err
			}
		}
		for _, a := range snap.Apps {
			if a == nil || a.ID == "" {
				return fmt.Errorf("项目缺少 ID")
			}
			current, err := q.GetApp(a.ID)
			if err != nil {
				return err
			}
			item := *a
			if current == nil {
				item.LastStatus = "stopped"
				if err := q.CreateApp(&item); err != nil {
					return err
				}
			} else {
				// Absence in a legacy export is distinct from an explicit [].
				if item.AccessLinks == nil {
					item.AccessLinks = current.AccessLinks
				}
				if err := q.UpdateApp(&item); err != nil {
					return err
				}
			}
		}
		if err := q.saveSettings(snap.Settings); err != nil {
			return err
		}
		for _, p := range snap.ReleaseProfiles {
			if p == nil || p.AppID == "" {
				return fmt.Errorf("发布配置缺少项目 ID")
			}
			if err := q.UpsertReleaseProfile(p); err != nil {
				return err
			}
		}
		return nil
	})
}
