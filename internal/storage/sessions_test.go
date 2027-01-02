package storage

import (
	"strings"
	"testing"
	"time"
)

func TestStoredSessionExpiryAndCascade(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	u, err := s.CreateUser(ctx, "session-user", "hash")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	hash := strings.Repeat("a", 64)
	if err = s.CreateSession(ctx, u.ID, hash, now+600); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SessionActive(ctx, u.ID, hash, now); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := s.SessionActive(ctx, u.ID, hash, now+600); err != nil || ok {
		t.Fatal("expired", ok, err)
	}
	if _, err = s.db.ExecContext(ctx, `DELETE FROM users WHERE id=?`, u.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_sessions WHERE token_hash=?`, hash).Scan(&n); err != nil || n != 0 {
		t.Fatal("not cascaded", n, err)
	}
}
