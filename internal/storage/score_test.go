package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/zerocracy"
)

func TestVerifiedScoreBudgetAndCorrection(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	owner, err := s.CreateUser(ctx, "owner", "hash")
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := s.CreateUser(ctx, "outsider", "hash")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Project{Name: "ledger", OwnerID: owner.ID, RepoURL: "fixture"}
	if err = s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"author", "reviewer", "unverified"} {
		if _, err = s.db.ExecContext(ctx, "INSERT INTO authors(project_id,name,email,login,verified) VALUES (?,?,?,?,?)", p.ID, name, name+"@example.test", name, name != "unverified"); err != nil {
			t.Fatal(err)
		}
	}
	authors, err := s.ListAuthors(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, a := range authors {
		ids[a.Name] = a.ID
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	root := domain.ScoreResultEvent{EventKey: "card:1", ResultKey: "issue:42", AuthorID: ids["author"], Points: 7, Budget: 10, Title: "accepted", Role: "developer", At: at, Evidence: "checked", AcceptedBy: owner.ID, PRIDs: []int{7}}
	child := root
	child.EventKey = "card:2"
	child.AuthorID = ids["reviewer"]
	child.Role = "reviewer"
	child.Points = 3
	child.PRIDs = nil
	save := func(events ...domain.ScoreResultEvent) error {
		return s.tx(ctx, func(tx *sql.Tx) error { return s.acceptScoreResults(ctx, tx, p.ID, events) })
	}
	if err = save(root, child); err != nil {
		t.Fatal(err)
	}
	duplicate := root
	duplicate.EventKey = "card:9"
	duplicate.Points = 10
	if err = save(duplicate); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate root: %v", err)
	}
	duplicate.ResultKey = "board:9"
	if err = save(duplicate); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate PR: %v", err)
	}
	duplicate.PRIDs = nil
	duplicate.AuthorID = ids["unverified"]
	if err = save(duplicate); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("unverified recipient: %v", err)
	}
	duplicate.AuthorID = ids["author"]
	duplicate.AcceptedBy = outsider.ID
	if err = save(duplicate); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("non-owner: %v", err)
	}
	zero := root
	zero.EventKey = "card:3"
	zero.ResultKey = "board:3"
	zero.Budget = 0
	zero.Points = 0
	zero.AuthorID = 0
	zero.PRIDs = nil
	if err = save(zero); err != nil {
		t.Fatal(err)
	}
	pol := zerocracy.DefaultPolicy()
	pol.IssueClosed = 500
	data, _ := json.Marshal(pol)
	if err = s.SaveScoringPolicy(ctx, p.ID, string(data)); err != nil {
		t.Fatal(err)
	}
	var versions int
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM score_policy_versions WHERE project_id=?", p.ID).Scan(&versions); err != nil || versions != 2 {
		t.Fatalf("versions %d %v", versions, err)
	}
	if err = s.CorrectScoreResult(ctx, p.ID, outsider.ID, "card:1", "bad", -1, "fabricated"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider correction: %v", err)
	}
	if err = s.CorrectScoreResult(ctx, p.ID, owner.ID, "card:1", "too-high", 1, "over budget"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("extra credit: %v", err)
	}
	if err = s.CorrectScoreResult(ctx, p.ID, owner.ID, "card:1", "fix", -2, "documented correction"); err != nil {
		t.Fatal(err)
	}
	if err = s.CorrectScoreResult(ctx, p.ID, owner.ID, "card:1", "fix", -2, "repeat"); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("replayed correction %v", err)
	}
	before, err := s.ListScoreResults(ctx, p.ID, at.Add(time.Minute))
	if err != nil || len(before) != 3 {
		t.Fatalf("past ledger: %v %v", before, err)
	}
	events, err := s.ListScoreResults(ctx, p.ID, time.Now().Add(time.Minute))
	if err != nil || len(events) != 4 {
		t.Fatalf("all ledger: %v %v", events, err)
	}
	ds := &domain.Dataset{ScoreLedgerLoaded: true, ScoreResultEvents: events}
	res := zerocracy.Evaluate(ds, domain.Period{From: at.Add(-time.Minute), To: time.Now().Add(time.Minute)}, nil, pol)
	if res.AcceptedTotal != 8 || res.LegacyTotal != 0 || len(res.Scores) != 2 {
		t.Fatalf("result %+v", res)
	}
	if err = s.DeleteProject(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM score_result_events").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("cascade %d %v", remaining, err)
	}
}

// Exercise the real migration against a fixture with a historical board award,
// rather than invent an acceptance or an historical policy version.
func TestLegacyScoreMigrationPreservesSnapshot(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	p := domain.Project{Name: "legacy", RepoURL: "fixture"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	res, err := s.db.ExecContext(ctx, "INSERT INTO authors(project_id,name,email,login) VALUES (?,?,?,?)", p.ID, "old name", "old@example.test", "old")
	if err != nil {
		t.Fatal(err)
	}
	author, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	if _, err = s.db.ExecContext(ctx, "INSERT INTO board_awards(project_id,card_id,author_id,points,title,closed_at) VALUES (?,?,?,?,?,?)", p.ID, 9, author, 11, "historical task", unix(at)); err != nil {
		t.Fatal(err)
	}
	// Recreate the pre-021 schema in an isolated temporary test DB.
	for _, stmt := range []string{"DROP TABLE score_result_prs", "DROP TABLE score_result_events", "DROP TABLE score_results", "DROP TABLE score_policy_versions", "DELETE FROM schema_migrations WHERE version=021"} {
		if _, err = s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE authors SET name='new name' WHERE id=?", author); err != nil {
		t.Fatal(err)
	}
	end := time.Now().UTC().Add(time.Hour)
	ds, err := s.LoadDataset(ctx, p.ID, end)
	if err != nil {
		t.Fatal(err)
	}
	events := ds.ScoreResultEvents
	if len(events) != 1 || !events[0].Legacy || events[0].AuthorName != "old name" || events[0].Points != 11 || events[0].PolicyVersion != 0 || events[0].AcceptedBy != 0 {
		t.Fatalf("legacy provenance: %+v", events)
	}
	r := zerocracy.Evaluate(ds, domain.Period{From: at.Add(-time.Minute), To: end}, nil, zerocracy.DefaultPolicy())
	if r.AcceptedTotal != 0 || r.LegacyTotal != 11 || r.Total != 11 || len(r.Events) != 1 || r.Scores[0].Share != 0 {
		t.Fatalf("legacy only: %+v", r)
	}
}
