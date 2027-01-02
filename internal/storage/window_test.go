package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
)

// 20 000 коммитов за пять с половиной лет, по три файла на коммит.
// Сравниваем полную выгрузку и окно для двух недель с историей владения.
func BenchmarkLoadHistory(b *testing.B) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "history.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	p := domain.Project{Name: "history", RepoURL: "local"}
	if err := s.CreateProject(ctx, &p); err != nil {
		b.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO authors(project_id,name) VALUES(1,'tester')`,
		`WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<20000)
 INSERT INTO commits(project_id,sha,author_id,authored_at,message)
 SELECT 1,printf('%040x',i),1,1600000000+i*8640,'change' FROM seq`,
		`INSERT INTO file_changes(project_id,sha,path,additions,deletions)
 SELECT 1,sha,printf('file%d-%d.go',rowid%1000,n),3,1 FROM commits
 CROSS JOIN (SELECT 1 AS n UNION ALL SELECT 2 UNION ALL SELECT 3)`,
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			b.Fatal(err)
		}
	}
	to := time.Unix(1600000000+20000*8640+1, 0)
	for _, window := range []bool{false, true} {
		name := "full"
		if window {
			name = "window"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var ds *domain.Dataset
				if window {
					ds, err = s.LoadWindow(ctx, p.ID, to.AddDate(0, 0, -372), to, true)
				} else {
					ds, err = s.LoadDataset(ctx, p.ID, to)
				}
				if err != nil {
					b.Fatal(err)
				}
				if window && (len(ds.Commits) != 3720 || len(ds.EarlierChanges) != 3000) || !window && len(ds.Commits) != 20000 {
					b.Fatalf("data: %d / %d", len(ds.Commits), len(ds.EarlierChanges))
				}
			}
		})
	}
}

func TestSharedHistoryIsolation(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	p := domain.Project{Name: "shared", RepoURL: "local"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	from, to := now.Add(-time.Hour), now.Add(time.Hour)
	changes := make([]domain.Commit, 501)
	for i := range changes {
		changes[i] = domain.Commit{SHA: fmt.Sprintf("%040x", i), AuthoredAt: now, AuthorName: "a", AuthorEmail: "a@example.org", Files: []domain.FileChange{{Path: "main.go", Additions: 1}}}
	}
	changes[0].AuthoredAt = from.Add(-time.Second)
	if err := s.SaveCommits(ctx, p.ID, changes); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			<-gate
			ds, err := s.LoadWindow(ctx, p.ID, from, to, true)
			if err != nil || len(ds.Commits) != 500 || len(ds.EarlierChanges) != 1 {
				t.Errorf("history: %v", err)
				return
			}
			if ds.Commits[0].Files[0].Path != "main.go" || ds.EarlierChanges[0].Lines != 1 {
				t.Error("another reader mutated history")
			}
			ds.Commits[0].Files[0].Path = fmt.Sprint(i)
			ds.EarlierChanges[0].Lines = i
		})
	}
	close(gate)
	wg.Wait()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.LoadWindow(cancelled, p.ID, from, to, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := s.SyncCommits(ctx, p.ID, nil, map[string]bool{changes[1].SHA: true}); err != nil {
		t.Fatal(err)
	}
	ds, err := s.LoadWindow(ctx, p.ID, from, to, false)
	if err != nil || len(ds.Commits) != 499 || len(ds.EarlierChanges) != 0 {
		t.Fatal("stale snapshot", err)
	}
}

func TestHistoryQueryPlan(t *testing.T) {
	s := newStore(t)
	rows, err := s.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+earlierChangesSQL, 1, 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		t.Log(detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryFileMetadata(t *testing.T) {
	s, ctx := newStore(t), t.Context()
	p := domain.Project{Name: "file-history", RepoURL: "local"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	files := []domain.FileChange{
		{Path: "old.go", Kind: "add", Additions: 5},
		{Path: "new.go", PreviousPath: "old.go", Kind: "rename"},
		{Path: "removed.go", Kind: "delete", Deletions: 5},
		{Path: "asset.png", Kind: "modify", Binary: true},
	}
	var input []domain.Commit
	for i, change := range files {
		input = append(input, domain.Commit{SHA: fmt.Sprintf("%040x", i+1), AuthoredAt: now.Add(time.Duration(i) * time.Minute), AuthorName: "dev", AuthorEmail: "dev@example.org", Files: []domain.FileChange{change}})
	}
	if err := s.SaveCommits(ctx, p.ID, input); err != nil {
		t.Fatal(err)
	}
	period := domain.Period{From: now.Add(-time.Hour), To: now.Add(time.Hour)}
	ds, err := s.LoadWindow(ctx, p.ID, period.From, period.To, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Commits) != len(files) {
		t.Fatalf("commits: got %d, want %d", len(ds.Commits), len(files))
	}
	for i, c := range ds.Commits {
		if len(c.Files) != 1 || c.Files[0] != files[i] {
			t.Errorf("commit %s: got %+v, want %+v", c.SHA, c.Files, files[i])
		}
	}
	// Neither the old name nor the deleted path is a live file. A pure
	// rename and an unmeasurable binary change do not prove ownership.
	k := metrics.Compute(ds, period, nil, metrics.DefaultOptions()).Knowledge
	if k.Tracked != 2 || k.Uncertain != 2 || k.Clear != 0 {
		t.Errorf("unexpected knowledge coverage: %+v", k)
	}
}
