package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"teampulse/internal/domain"
)

// DeleteEmptyAccount removes the authenticated account only when no project
// belongs to it, revoking its login and notification bindings in shared review
// workflows. All changes commit together. No project is silently removed.
func (s *Store) DeleteEmptyAccount(ctx context.Context, id int64) error {
	if id <= 0 {
		return domain.ErrNotFound
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var login string
		err := tx.QueryRowContext(ctx, `SELECT login FROM users WHERE id=?`, id).Scan(&login)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id=? AND NOT EXISTS (SELECT 1 FROM projects WHERE owner_id=?)`, id, id)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("%w: сначала удалите свои проекты отдельно", domain.ErrConflict)
		}
		return revokeAccountReviewFlows(ctx, tx, id, login)
	})
}

func revokeAccountReviewFlows(ctx context.Context, tx *sql.Tx, id int64, login string) error {
	rows, err := tx.QueryContext(ctx, `SELECT project_id,payload,lease_until FROM review_flow r WHERE EXISTS (
      SELECT 1 FROM json_each(r.payload,'$.Members') m WHERE json_extract(m.value,'$.UserID')=?
      OR (COALESCE(json_extract(m.value,'$.UserID'),0)=0 AND json_extract(m.value,'$.User')=? COLLATE NOCASE)
    )`, id, login)
	if err != nil {
		return err
	}
	defer rows.Close()
	type flow struct {
		project int64
		payload string
		lease   int64
	}
	var flows []flow
	for rows.Next() {
		var f flow
		if err := rows.Scan(&f.project, &f.payload, &f.lease); err != nil {
			return err
		}
		// A leased workflow may be performing external writes. Never revoke
		// mid-flight; retry when its bounded lease expires.
		if f.lease > time.Now().Unix() {
			return domain.ErrSyncActive
		}
		flows = append(flows, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, f := range flows {
		var root map[string]json.RawMessage
		if err := json.Unmarshal([]byte(f.payload), &root); err != nil {
			return err
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(root["Members"], &members); err != nil {
			return err
		}
		for key, raw := range members {
			var member map[string]json.RawMessage
			if err := json.Unmarshal(raw, &member); err != nil {
				return err
			}
			var bound int64
			var name string
			if v, ok := member["UserID"]; ok {
				if err := json.Unmarshal(v, &bound); err != nil {
					return err
				}
			}
			if v, ok := member["User"]; ok {
				if err := json.Unmarshal(v, &name); err != nil {
					return err
				}
			}
			if bound != id && !(bound == 0 && strings.EqualFold(name, login)) {
				continue
			}
			for _, field := range []string{"UserID", "User", "Chat", "TGUser", "Token", "Expires"} {
				delete(member, field)
			}
			value, err := json.Marshal(member)
			if err != nil {
				return err
			}
			members[key] = value
		}
		raw, err := json.Marshal(members)
		if err != nil {
			return err
		}
		root["Members"] = raw
		payload, err := json.Marshal(root)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE review_flow SET payload=?,version=version+1,lease_until=0 WHERE project_id=?`, string(payload), f.project); err != nil {
			return err
		}
	}
	return nil
}
