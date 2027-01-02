package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"teampulse/internal/domain"
)

func (s *Store) Pulls(ctx context.Context, id int64) ([]*domain.Pull, []domain.Assignment, domain.ReviewConfig, domain.PullCache, error) {
	cfg := domain.DefaultReviewConfig()
	meta := domain.PullCache{}
	var conf, cache string
	err := s.db.QueryRowContext(ctx, "SELECT coalesce(config,''),coalesce(cache,'') FROM pull_settings WHERE project_id=?", id).Scan(&conf, &cache)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, cfg, meta, err
	}
	if conf != "" {
		if err = json.Unmarshal([]byte(conf), &cfg); err != nil {
			return nil, nil, cfg, meta, err
		}
	}
	if cache != "" {
		if err = json.Unmarshal([]byte(cache), &meta); err != nil {
			return nil, nil, cfg, meta, err
		}
	}
	pulls, err := readPullRows[*domain.Pull](ctx, s, id, "SELECT snapshot FROM pull_cache WHERE project_id=? ORDER BY created,iid")
	if err != nil {
		return nil, nil, cfg, meta, err
	}
	audit, err := readPullRows[domain.Assignment](ctx, s, id, "SELECT entry FROM pull_assignments WHERE project_id=? ORDER BY id")
	return pulls, audit, cfg, meta, err
}

func readPullRows[T any](ctx context.Context, s *Store, id int64, query string) ([]T, error) {
	rows, err := s.db.QueryContext(ctx, query, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var data string
		var v T
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(data), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) SavePulls(ctx context.Context, id int64, pulls []*domain.Pull, meta domain.PullCache) error {
	return s.savePulls(ctx, id, pulls, meta, nil)
}
func (s *Store) SaveSyncedPulls(ctx context.Context, id int64, pulls []*domain.Pull, meta domain.PullCache, mrs []domain.MergeRequest) error {
	return s.savePulls(ctx, id, pulls, meta, mrs)
}
func (s *Store) savePulls(ctx context.Context, id int64, pulls []*domain.Pull, meta domain.PullCache, mrs []domain.MergeRequest) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := saveMergeRequests(ctx, tx, id, mrs); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, "INSERT INTO pull_cache VALUES(?,?,?,?) ON CONFLICT(project_id,iid) DO UPDATE SET snapshot=excluded.snapshot,created=excluded.created")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, p := range pulls {
			b, err := json.Marshal(p)
			if err != nil {
				return err
			}
			if _, err = stmt.ExecContext(ctx, id, p.IID, p.CreatedAt.Unix(), string(b)); err != nil {
				return err
			}
		}
		b, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO pull_settings(project_id,cache) VALUES(?,?) ON CONFLICT(project_id) DO UPDATE SET cache=excluded.cache", id, string(b))
		return err
	})
}

func (s *Store) SaveReviewConfig(ctx context.Context, id int64, c domain.ReviewConfig) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO pull_settings(project_id,config) VALUES(?,?) ON CONFLICT(project_id) DO UPDATE SET config=excluded.config", id, string(b))
	return err
}

func (s *Store) RecordAssignment(ctx context.Context, id int64, a domain.Assignment) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO pull_assignments(project_id,iid,entry) VALUES(?,?,?)", id, a.IID, string(b))
	return err
}

func (s *Store) CachedPull(ctx context.Context, id int64, iid int) (*domain.Pull, error) {
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT snapshot FROM pull_cache WHERE project_id=? AND iid=?", id, iid).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pr domain.Pull
	if err = json.Unmarshal([]byte(data), &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}
