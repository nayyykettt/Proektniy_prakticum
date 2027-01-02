package storage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"teampulse/internal/domain"
	"testing"
)

func TestReviewIdentityMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "review.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(ctx, "member", "hash")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Project{Name: "migration", RepoURL: "test"}
	if err = s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	raw := `{"Members":{"a":{"User":"MEMBER","Name":"A"},"b":{"User":"missing","Name":"B"}},"Policy":{"Hours":15}}`
	if _, err = s.db.ExecContext(ctx, `INSERT INTO review_flow(project_id,payload) VALUES (?,?)`, p.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version=19`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	type member struct {
		User, Name string
		UserID     int64
	}
	type flow struct {
		Members map[string]member
		Policy  map[string]int
	}
	var f flow
	if _, err = s.ReadFlow(ctx, p.ID, &f, false); err != nil {
		t.Fatal(err)
	}
	if f.Members["a"].UserID != u.ID || f.Members["b"].UserID != 0 || f.Members["b"].Name != "B" || f.Policy["Hours"] != 15 {
		b, _ := json.Marshal(f)
		t.Fatal(string(b))
	}
	// A stale lease must not be allowed to restore a binding to a deleted ID.
	v, err := s.ReadFlow(ctx, p.ID, &f, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.ReleaseFlow(p.ID, v)
	if _, err = s.db.ExecContext(ctx, `DELETE FROM users WHERE id=?`, u.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveFlow(ctx, p.ID, v, f); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale binding save: %v", err)
	}
}
