package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"teampulse/internal/domain"
)

// ReadFlow читает состояние проекта. Для записи аренда с номером версии
// предотвращает перезапись после падения или зависания другого процесса.
func (s *Store) ReadFlow(ctx context.Context, id int64, dst any, lock bool) (int64, error) {
	var b string
	var v int64
	var row *sql.Row
	if lock {
		row = s.db.QueryRowContext(ctx, `INSERT INTO review_flow(project_id,lease_until,version) VALUES(?,unixepoch()+180,1)
  ON CONFLICT(project_id) DO UPDATE SET lease_until=excluded.lease_until,version=version+1 WHERE lease_until<=unixepoch()
  RETURNING version,payload`, id)
	} else {
		row = s.db.QueryRowContext(ctx, "SELECT version,payload FROM review_flow WHERE project_id=?", id)
	}
	if err := row.Scan(&v, &b); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if lock {
				return 0, domain.ErrSyncActive
			}
			return 0, nil
		}
		return 0, err
	}
	if err := json.Unmarshal([]byte(b), dst); err != nil {
		if lock {
			s.ReleaseFlow(id, v)
		}
		return 0, err
	}
	return v, nil
}

func (s *Store) ReleaseFlow(id, v int64) {
	s.db.Exec("UPDATE review_flow SET lease_until=0 WHERE project_id=? AND version=?", id, v)
}

// SaveFlow сохраняет состояние и журнал всех назначений за проход одной транзакцией.
func (s *Store) SaveFlow(ctx context.Context, id, v int64, src any, entries ...*domain.Assignment) error {
	return s.writeFlow(ctx, id, v, src, 0, entries...)
}

// StageReview фиксирует подтверждение пользователя и задачу сверки до
// внешней записи. В случае падения сервера повторяется только чтение GitHub.
func (s *Store) StageReview(ctx context.Context, id, v int64, src any, iid int) error {
	return s.writeFlow(ctx, id, v, src, iid)
}

func (s *Store) writeFlow(ctx context.Context, id, v int64, src any, check int, entries ...*domain.Assignment) error {
	b, e := json.Marshal(src)
	if e != nil {
		return e
	}
	return s.tx(ctx, func(t *sql.Tx) error {
		// A member binding must still refer to a live account at commit time.
		// Prevent a lease acquired before account deletion from restoring the binding.
		var stale int
		if e := t.QueryRowContext(ctx, `SELECT COUNT(*) FROM json_each(?, '$.Members') m
            WHERE COALESCE(json_extract(m.value, '$.UserID'),0)>0 AND NOT EXISTS(
                SELECT 1 FROM users u WHERE u.id=json_extract(m.value,'$.UserID'))`, string(b)).Scan(&stale); e != nil {
			return e
		}
		if stale != 0 {
			return domain.ErrConflict
		}
		res, e := t.ExecContext(ctx, "UPDATE review_flow SET payload=?,next_run=0 WHERE project_id=? AND version=? AND lease_until>unixepoch()", string(b), id, v)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return domain.ErrSyncActive
		}
		if check != 0 {
			_, e = t.ExecContext(ctx, "INSERT INTO review_hooks(project_id,delivery,iid,received) VALUES(?,'local-' || ?,?,unixepoch())", id, v, check)
			if e != nil {
				return e
			}
		}
		for _, entry := range entries {
			if entry == nil {
				continue
			}
			data, e := json.Marshal(entry)
			if e != nil {
				return e
			}
			if _, e = t.ExecContext(ctx, "INSERT INTO pull_assignments(project_id,iid,entry) VALUES(?,?,?)", id, entry.IID, string(data)); e != nil {
				return e
			}
		}
		return nil
	})
}
func (s *Store) Hook(ctx context.Context, id int64, delivery string, iid int) error {
	_, e := s.db.ExecContext(ctx, "INSERT OR IGNORE INTO review_hooks(project_id,delivery,iid,received) VALUES(?,?,?,unixepoch())", id, delivery, iid)
	return e
}
func (s *Store) PendingHook(ctx context.Context, id int64) (int64, int, error) {
	var n int64
	var iid int
	e := s.db.QueryRowContext(ctx, `SELECT max(rowid),iid FROM review_hooks WHERE project_id=? AND processed=0 AND retry_at<=unixepoch()
 GROUP BY iid ORDER BY min(rowid) LIMIT 1`, id).Scan(&n, &iid)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return n, iid, e
}
func (s *Store) FinishHooks(ctx context.Context, id, n int64, iid int) error {
	_, e := s.db.ExecContext(ctx, "UPDATE review_hooks SET processed=1 WHERE project_id=? AND rowid<=? AND (iid=? OR ?=0)", id, n, iid, iid)
	return e
}
func (s *Store) ProjectBots(ctx context.Context) (map[int64]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT project_id,json_extract(payload,'$.ProjectBot') FROM review_flow WHERE json_type(payload,'$.ProjectBot')='object'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bots := map[int64]string{}
	for rows.Next() {
		var id int64
		var cfg string
		if err := rows.Scan(&id, &cfg); err != nil {
			return nil, err
		}
		bots[id] = cfg
	}
	return bots, rows.Err()
}
func (s *Store) BotCursor(ctx context.Context) (int64, error) { return s.InboxCursor(ctx, 1) }
func (s *Store) InboxCursor(ctx context.Context, key int64) (int64, error) {
	var i int64
	e := s.db.QueryRowContext(ctx, "SELECT coalesce(max(cursor),0) FROM review_bot WHERE id=?", key).Scan(&i)
	return i, e
}
func (s *Store) AdvanceInbox(ctx context.Context, key, i int64) error {
	_, e := s.db.ExecContext(ctx, "INSERT OR REPLACE INTO review_bot VALUES(?,?)", key, i)
	return e
}

func (s *Store) PullGeneration(ctx context.Context, id int64) (int64, error) {
	var n int64
	e := s.db.QueryRowContext(ctx, "SELECT generation FROM pull_settings WHERE project_id=?", id).Scan(&n)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return n, e
}

// ReviewDue позволяет не брать блокировку и не загружать PR при простое.
// Версия pull_settings меняется в той же транзакции, что и снимки.
func (s *Store) ReviewDue(ctx context.Context, id int64) (bool, int64, error) {
	var due bool
	var generation int64
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(p.generation,0),
 CASE WHEN r.project_id IS NULL THEN EXISTS(SELECT 1 FROM pull_cache WHERE project_id=?)
 ELSE r.lease_until<=unixepoch() AND (r.next_run<=unixepoch() OR r.checked_generation<>coalesce(p.generation,0)) END
 FROM (SELECT ? AS id) x LEFT JOIN pull_settings p ON p.project_id=x.id LEFT JOIN review_flow r ON r.project_id=x.id`, id, id).Scan(&generation, &due)
	return due, generation, err
}

func (s *Store) ScheduleReviews(ctx context.Context, id, version, generation int64, next time.Time) error {
	res, err := s.db.ExecContext(ctx, "UPDATE review_flow SET next_run=?,checked_generation=? WHERE project_id=? AND version=? AND lease_until>unixepoch()", next.Unix(), generation, id, version)
	if err != nil {
		return err
	}
	return mustAffect(res)
}

func (s *Store) RetryHooks(ctx context.Context, id, n int64, iid int, after time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE review_hooks SET retry_at=max(?,unixepoch()+min(3600,30 << min(attempts,7))),attempts=attempts+1
 WHERE project_id=? AND rowid<=? AND iid=? AND processed=0`, after.Unix(), id, n, iid)
	return err
}

func (s *Store) PullMeta(ctx context.Context, id int64) (domain.PullCache, error) {
	var m domain.PullCache
	var b string
	e := s.db.QueryRowContext(ctx, "SELECT coalesce(cache,'{}') FROM pull_settings WHERE project_id=?", id).Scan(&b)
	if errors.Is(e, sql.ErrNoRows) {
		return m, nil
	}
	if e != nil {
		return m, e
	}
	return m, json.Unmarshal([]byte(b), &m)
}

// ReviewInvitations only exposes the title and review link. Full project
// access is separate and still belongs to the project owner.
func (s *Store) ReviewInvitations(ctx context.Context, u domain.User) ([]domain.Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.name FROM projects p
 JOIN review_flow r ON p.id=r.project_id
 WHERE coalesce(p.owner_id,0)<>? AND EXISTS (
   SELECT 1 FROM json_each(r.payload,'$.Members') m
   WHERE json_extract(m.value,'$.User')=? COLLATE NOCASE
     AND json_extract(m.value,'$.Status')<>'fired'
 ) ORDER BY p.name,p.id`, u.ID, u.Login)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Project
	for rows.Next() {
		var p domain.Project
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// WakeReviewNotices picks up work queued while the bot was not configured.
// Delivery still observes the due date, backoff and the current review state.
func (s *Store) WakeReviewNotices(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE review_flow SET next_run=0 WHERE next_run>0 AND EXISTS (
 SELECT 1 FROM json_each(payload,'$.Jobs') j WHERE json_extract(j.value,'$.Done')=0
 )`)
	return err
}
