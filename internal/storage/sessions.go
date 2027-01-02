package storage

import (
	"context"
	"database/sql"
	"time"
)

// CreateSession persists only the SHA-256 hash and expiry of a fresh cookie.
func (s *Store) CreateSession(ctx context.Context, userID int64, hash string, expires int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE expires_at <= ?`, time.Now().Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO user_sessions(token_hash,user_id,expires_at) VALUES (?,?,?)`, hash, userID, expires)
		return err
	})
}

func (s *Store) SessionActive(ctx context.Context, userID int64, hash string, now int64) (bool, error) {
	var active bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_sessions WHERE token_hash=? AND user_id=? AND expires_at>?)`, hash, userID, now).Scan(&active)
	return active, err
}

func (s *Store) RevokeSession(ctx context.Context, userID int64, hash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE token_hash=? AND user_id=?`, hash, userID)
	return err
}
