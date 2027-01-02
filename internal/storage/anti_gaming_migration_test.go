package storage

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/zerocracy"
)

// A real schema-v20 fixture, not a new database tampered after migration.
// Legacy awards and old reports survive, but the new verified journal must
// not fabricate proof, turn historical imported/accepted tasks into points,
// declare identities verified, or infer historical team membership.
func TestAntiGamingLegacyMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "prior.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(0)")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err = db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY)")
	for i := 1; i <= 20; i++ {
		names, err := fs.Glob(migrations, fmt.Sprintf("migrations/%03d_*.sql", i))
		if err != nil || len(names) != 1 {
			t.Fatalf("migration %d missing: %v %v", i, names, err)
		}
		body, err := migrations.ReadFile(names[0])
		if err != nil {
			t.Fatal(err)
		}
		exec(string(body))
		exec("INSERT INTO schema_migrations(version) VALUES(?)", i)
	}
	old := time.Now().UTC().AddDate(0, 0, -30).Truncate(time.Second).Unix()
	exec("INSERT INTO users(id,login,password_hash,created_at) VALUES(1,'fixture-owner','placeholder',?)", old)
	exec("INSERT INTO projects(id,owner_id,name,repo_url,created_at) VALUES(7,1,'legacy fixture','x',?)", old)
	exec("INSERT INTO authors(id,project_id,name,email) VALUES(8,7,'Legacy author','old@example.test')")
	exec("INSERT INTO authors(id,project_id,name,login) VALUES(9,7,'Legacy reviewer','legacy-reviewer')")
	exec("INSERT INTO board_awards(project_id,card_id,author_id,points,title,closed_at) VALUES(7,11,8,7,'Historical paid card',?)", old)
	exec("INSERT INTO accepted_tasks(project_id,card_id,author_id,title,task_type,task_size,accepted_at,issue_iid) VALUES(7,11,8,'Historical paid card','','',?,NULL),(7,12,8,'Historical zero-point issue','','',?,42)", old, old)
	exec("INSERT INTO issues(project_id,iid,title,state,assignee_id,created_at,closed_at) VALUES(7,42,'Issue','closed',8,?,?)", old-100, old)
	exec("INSERT INTO commits(project_id,sha,author_id,authored_at,message,additions) VALUES(7,'historical-commit',8,?,'feat: fake #42',100)", old)
	exec("INSERT INTO merge_requests(project_id,iid,title,author_id,state,created_at,merged_at,additions,deletions) VALUES(7,1,'Historical merge',8,'merged',?,?,100,0)", old-100, old)
	exec("INSERT INTO mr_reviews(project_id,iid,author_id,at,comments) VALUES(7,1,9,?,100)", old-10)
	exec("INSERT INTO teams(id,project_id,name) VALUES(2,7,'old roster')")
	exec("INSERT INTO team_members(team_id,author_id) VALUES(2,8)")
	archived := `{"contribution":{"total":123,"events":[{"reason":"old scoring rules","points":123}]}}`
	exec("INSERT INTO reports(id,project_id,from_ts,to_ts,generated_at,trigger,payload) VALUES(5,7,?,?,?,'legacy-report',?)", old-200, old+200, old+200, []byte(archived))
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	beginMigration := time.Now().UTC().Truncate(time.Second)
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Now().UTC().Add(time.Hour)
	rows, err := s.ListScoreResults(ctx, 7, at)
	if err != nil || len(rows) != 1 {
		t.Fatalf("migration fabricated or lost awards: %+v %v", rows, err)
	}
	if row := rows[0]; !row.Legacy || row.Points != 7 || row.Budget != 7 || row.AcceptedBy != 0 || row.PolicyVersion != 0 || row.At.Unix() != old || row.AuthorID != 8 {
		t.Fatalf("legacy record not faithfully stored: %+v", row)
	}
	p := domain.Period{From: time.Unix(old-200, 0), To: at}
	ds, err := s.LoadWindow(ctx, 7, p.From, p.To, true)
	if err != nil {
		t.Fatal(err)
	}
	c := zerocracy.Evaluate(ds, p, nil, zerocracy.DefaultPolicy())
	if c.AcceptedTotal != 0 || c.LegacyTotal != 7 {
		t.Fatalf("legacy raw sources were credited as new verified results: %+v", c)
	}
	authors, err := s.ListAuthors(ctx, 7)
	if err != nil || len(authors) != 2 {
		t.Fatalf("authors: %+v %v", authors, err)
	}
	for _, a := range authors {
		if a.Verified {
			t.Fatalf("migration falsely confirmed identity: %+v", a)
		}
	}
	history, err := s.TeamMemberships(ctx, 7, 2)
	if err != nil || len(history) != 1 || history[0].From.Before(beginMigration) {
		t.Fatalf("migration inferred historical membership: %+v %v", history, err)
	}
	report, err := s.GetReport(ctx, 5)
	if err != nil || string(report.Payload) != archived {
		t.Fatalf("archived report overwritten: %+v %v", report, err)
	}
	for _, table := range []string{"board_plan_audit", "board_result_evidence", "mr_review_events"} {
		var n int
		if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s contains invented new evidence: %d %v", table, n, err)
		}
	}
}
