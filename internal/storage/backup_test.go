package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/secure"
)

func TestBackupDuringWrites(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := filepath.Join(dir, "live.db")
	s, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	box, _ := secure.NewBox([]byte("backup-test-key-123"))
	token, _ := box.Encrypt("synthetic-only")
	p := domain.Project{Name: "fixture", TokenEnc: token, RepoURL: "local"}
	if err = s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	write := func(n int) error {
		return s.SaveCommits(ctx, p.ID, []domain.Commit{{SHA: fmt.Sprintf("%040x", n), AuthorName: "author", AuthorEmail: "a@example.org", AuthoredAt: time.Now(), Files: []domain.FileChange{{Path: "a.go", Kind: "M"}}}})
	}
	if err = write(1); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for i := 2; ; i++ {
			select {
			case <-stop:
				done <- nil
				return
			case <-time.After(time.Millisecond):
				if e := write(i); e != nil {
					done <- e
					return
				}
			}
		}
	}()
	out := filepath.Join(dir, "backup")
	now := time.Now()
	meta, err := Backup(ctx, db, out, "test", box)
	close(stop)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Log("backup", time.Since(now))
	if meta.Schema < 25 || len(meta.SHA256) != 64 {
		t.Fatal("missing manifest fields")
	}
	if _, e := os.Stat(filepath.Join(out, "secret.key")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("key in snapshot")
	}
	for _, name := range []string{snapshotName, "manifest.json"} {
		info, e := os.Stat(filepath.Join(out, name))
		if e != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("bad permissions %s", name)
		}
	}
	if _, err := Restore(ctx, out, "", box); err != nil {
		t.Fatal(err)
	}
	wrong, _ := secure.NewBox([]byte("wrong-test-key-123"))
	target := filepath.Join(dir, "restored")
	if _, err := Restore(ctx, out, target, wrong); err == nil {
		t.Fatal("wrong key accepted")
	}
	now = time.Now()
	if _, err := Restore(ctx, out, target, box); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, filepath.Join(target, snapshotName))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	got, err := restored.GetProject(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := box.Decrypt(got.TokenEnc); err != nil || plain != "synthetic-only" {
		t.Fatal("token lost")
	}
	var commits, files int
	if err := restored.db.QueryRow("SELECT (SELECT count(*) FROM commits),(SELECT count(*) FROM file_changes)").Scan(&commits, &files); err != nil || commits < 1 || files != commits {
		t.Fatal("inconsistent snapshot", commits, files, err)
	}
	t.Log("restore and read", time.Since(now))
	if _, err := Restore(ctx, out, target, box); !errors.Is(err, os.ErrExist) {
		t.Fatal("existing target", err)
	}
	if err := os.WriteFile(filepath.Join(out, snapshotName), bytes.Repeat([]byte{0}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, out, "", box); err == nil {
		t.Fatal("corruption undetected")
	}
}

func TestBackupMissingSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "missing.db")
	if _, err := Backup(context.Background(), src, filepath.Join(dir, "out"), "dev", nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestRestorePreviousSchema(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	src := filepath.Join(dir, "previous.db")
	s, err := Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`ALTER TABLE issues DROP COLUMN auto_assignment;
 DELETE FROM schema_migrations WHERE version=25`); err != nil {
		t.Fatal(err)
	}
	p := domain.Project{Name: "upgrade", RepoURL: "local"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("INSERT INTO issues(project_id,iid,title,state,created_at) VALUES(?,7,'preserve','opened',1)", p.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	box, _ := secure.NewBox([]byte("synthetic-test-key"))
	out := filepath.Join(dir, "backup")
	target := filepath.Join(dir, "current")
	meta, err := Backup(ctx, src, out, "previous", box)
	if err != nil || meta.Schema != 24 {
		t.Fatal(err, meta.Schema)
	}
	if _, err = Restore(ctx, out, target, box); err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, filepath.Join(target, snapshotName))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if ok, e := st.ReserveAssignment(ctx, p.ID, 7); e != nil || !ok {
		t.Fatal("migration lost issue", e)
	}
	if ok, e := st.ReserveAssignment(ctx, p.ID, 7); e == nil || ok {
		t.Fatal("unconfirmed operation replayed")
	}
}

func TestSnapshotPredatesReviewFlow(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	src := filepath.Join(dir, "early.db")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, err := migrations.ReadFile("migrations/001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, string(first)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY);
	 INSERT INTO schema_migrations VALUES(1);
	 INSERT INTO projects(id,name,repo_url,created_at) VALUES(7,'fixture','local',1)`); err != nil {
		t.Fatal(err)
	}
	box, _ := secure.NewBox([]byte("synthetic-backup-test"))
	out := filepath.Join(dir, "snapshot")
	meta, err := Backup(ctx, src, out, "early", box)
	if err != nil || meta.Schema != 1 {
		t.Fatalf("early snapshot: schema=%d err=%v", meta.Schema, err)
	}
	restore := filepath.Join(dir, "restored")
	if _, err = Restore(ctx, out, restore, box); err != nil {
		t.Fatal(err)
	}
	st, err := Open(ctx, filepath.Join(restore, snapshotName))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got, err := st.GetProject(ctx, 7); err != nil || got.Name != "fixture" {
		t.Fatal("could not read restored project", err)
	}
	var schema int
	if err = db.QueryRowContext(ctx, "SELECT max(version) FROM schema_migrations").Scan(&schema); err != nil || schema != 1 {
		t.Fatal("live database changed", schema, err)
	}
}

func TestBackupRejectsIncompleteSnapshotAndCanRetry(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	src := filepath.Join(dir, "live.db")
	st, err := Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p := domain.Project{Name: "fixture", RepoURL: "local"}
	if err = st.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	box, _ := secure.NewBox([]byte("fixture-key-only-1"))
	token, err := box.Encrypt("synthetic-bot-token")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"ProjectBot": map[string]any{"Cipher": token}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.ExecContext(ctx, "INSERT INTO review_flow(project_id,payload) VALUES(?,?)", p.ID, string(data)); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "snapshot")
	wrong, _ := secure.NewBox([]byte("unused-fixture-key"))
	if _, err = Backup(ctx, src, out, "test", wrong); err == nil {
		t.Fatal("wrong key for stored bot accepted")
	}
	if _, err = os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed backup not cleaned up: %v", err)
	}
	if _, err = Backup(ctx, src, out, "test", box); err != nil {
		t.Fatal("retry:", err)
	}
	if _, err = Backup(ctx, src, out, "test", box); !errors.Is(err, os.ErrExist) {
		t.Fatal("existing backup should be preserved", err)
	}
	if _, err = Restore(ctx, out, "", box); err != nil {
		t.Fatal("existing snapshot became unreadable", err)
	}
	future := filepath.Join(dir, "future")
	if _, err = st.db.ExecContext(ctx, "INSERT INTO schema_migrations(version) VALUES(999999)"); err != nil {
		t.Fatal(err)
	}
	if _, err = Backup(ctx, src, future, "future", box); err == nil {
		t.Fatal("future snapshot reported usable")
	}
	if _, err = os.Lstat(future); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left unusable future-schema copy", err)
	}
}
