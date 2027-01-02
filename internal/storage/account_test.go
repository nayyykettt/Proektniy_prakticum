package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestAccountDeletionAndReviewBindings(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	owner, err := s.CreateUser(ctx, "owner", "hash")
	if err != nil {
		t.Fatal(err)
	}
	reviewer, err := s.CreateUser(ctx, "reviewer", "hash")
	if err != nil {
		t.Fatal(err)
	}
	p := &domain.Project{OwnerID: owner.ID, Name: "project", RepoURL: "x"}
	if err = s.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	payload := fmt.Sprintf(`{"Members":{"git-user":{"Login":"git-user","User":"Reviewer","UserID":%d,"Chat":1,"TGUser":2,"Token":"secret","Expires":"2030-01-01T00:00:00Z"},"git-other":{"Login":"git-other","User":"owner","UserID":%d,"Chat":3}},"Unrelated":"retained"}`, reviewer.ID, owner.ID)
	_, err = s.db.ExecContext(ctx, `INSERT INTO review_flow(project_id,payload,version,lease_until) VALUES(?,?,1,?)`, p.ID, payload, time.Now().Add(time.Minute).Unix())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteEmptyAccount(ctx, owner.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("owned project deletion must fail: %v", err)
	}
	if err = s.DeleteEmptyAccount(ctx, reviewer.ID); !errors.Is(err, domain.ErrSyncActive) {
		t.Fatalf("active lease: %v", err)
	}
	if _, err = s.GetUser(ctx, reviewer.ID); err != nil {
		t.Fatal("transaction did not roll back", err)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE review_flow SET lease_until=0 WHERE project_id=?`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteEmptyAccount(ctx, reviewer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.GetUser(ctx, reviewer.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("deleted user still exists", err)
	}
	anew, err := s.CreateUser(ctx, "Reviewer", "new_hash")
	if err != nil || anew.ID <= reviewer.ID {
		t.Fatalf("deleted user's ID reused: %+v %v", anew, err)
	}
	var got, other, unrelated string
	err = s.db.QueryRowContext(ctx, `SELECT json_extract(payload,'$.Members."git-user"'),json_extract(payload,'$.Members."git-other".User'),json_extract(payload,'$.Unrelated') FROM review_flow WHERE project_id=?`, p.ID).Scan(&got, &other, &unrelated)
	if err != nil || got != `{"Login":"git-user"}` || other != "owner" || unrelated != "retained" {
		t.Fatal("review binding cleanup did not preserve shared data", got, other, unrelated, err)
	}
	if _, err = s.GetProject(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.GetUser(ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
}

func TestUserIDMigrationPreservesLegacyAccount(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "prior.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(0)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	names, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range names {
		if i == 17 {
			break
		}
		b, e := migrations.ReadFile("migrations/" + n.Name())
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(b)); e != nil {
			t.Fatalf("%s: %v", n.Name(), e)
		}
		if _, e = db.Exec(`INSERT INTO schema_migrations(version) VALUES(?)`, i+1); e != nil {
			t.Fatal(e)
		}
	}
	if _, err = db.Exec(`INSERT INTO users(id,login,password_hash,created_at,oauth_identity) VALUES(20,'google-account','',1,'google:x');
INSERT INTO projects(id,owner_id,name,repo_url,created_at) VALUES(7,20,'mine','x',1)`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	user, err := s.OAuthUser(ctx, "google", "x")
	if err != nil || user.ID != 20 {
		t.Fatal("identity not preserved", user, err)
	}
	p, err := s.GetProject(ctx, 7)
	if err != nil || p.OwnerID != 20 {
		t.Fatal("project ownership not preserved", p, err)
	}
	if err = s.DeleteProject(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteEmptyAccount(ctx, 20); err != nil {
		t.Fatal(err)
	}
	user, err = s.OAuthUser(ctx, "google", "x")
	if err != nil || user.ID <= 20 {
		t.Fatal("identity reused", user, err)
	}
}
