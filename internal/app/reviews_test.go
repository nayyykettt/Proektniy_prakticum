package app

import (
	"math"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestReviewIndexAndRanking(t *testing.T) {
	a := newApp(t, true)
	ctx := t.Context()
	p := domain.Project{Name: "review", RepoURL: "local"}
	if err := a.Store.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	meta := domain.PullCache{GitHub: true, Blocked: map[string]bool{"inactive": true}, Accounts: map[string]string{}}
	var commits []domain.Commit
	for i, k := range []string{"writer", "anna", "bob", "inactive", "ci[bot]", "own", "future"} {
		meta.Accounts[k+"@users.noreply.github.com"] = k
		at := now.Add(-90 * 24 * time.Hour)
		if k == "future" {
			at = now.Add(time.Hour)
		}
		commits = append(commits, domain.Commit{SHA: k, AuthorName: "Same", AuthorEmail: k + "@users.noreply.github.com", AuthoredAt: at, Files: []domain.FileChange{{Path: "lib/x.go", Additions: 1000 + i}}})
	}
	commits = append(commits, domain.Commit{SHA: "move", AuthorEmail: "writer@users.noreply.github.com", AuthoredAt: now.Add(-time.Hour), Files: []domain.FileChange{{Path: "lib/m.go", PreviousPath: "lib/x.go", Kind: "rename"}}})
	if err := a.Store.SaveCommits(ctx, p.ID, commits); err != nil {
		t.Fatal(err)
	}
	pr := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 2, AuthorLogin: "writer", State: "opened", CreatedAt: now}, FilesOK: true, EventsOK: true, CommitsSHA: []string{"own"}, Changes: []domain.PullFile{
		{FileChange: domain.FileChange{Path: "lib/y.go", PreviousPath: "lib/m.go", Kind: "renamed"}},
		{FileChange: domain.FileChange{Path: "go.sum"}},
	}}
	fresh := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 1, State: "opened", CreatedAt: now.Add(-time.Minute)}, Remote: []string{"anna"}, EventsOK: true, FilesOK: true, Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "lib/new.go", Kind: "added"}}}}
	empty := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 3, State: "opened", CreatedAt: now}, EventsOK: true, FilesOK: true, Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "other/a"}}}}
	list := []*domain.Pull{pr, fresh, empty}
	if err := a.indexPulls(ctx, p.ID, list, meta); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.Store.SavePulls(ctx, p.ID, list, meta); err != nil {
			t.Fatal(err)
		}
	}
	board, err := a.ReviewBoard(ctx, p.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Rows) != 3 || board.Rows[0].IID != 1 || len(board.Rows[2].Ranking) != 0 {
		t.Fatal("FIFO or duplicate")
	}
	r := board.Rows[1]
	if len(r.Ranking) != 2 || r.Ranking[0].Key != "bob" || r.Ranking[1].Key != "anna" {
		t.Fatalf("ranking %+v", r.Ranking)
	}
	best := r.Ranking[0]
	expected := 100 * (40 + 20*best.Parts[1] + 15*.5 + 10) / 85
	if best.Parts[0] != 1 || best.Parts[2] != .5 || math.Abs(best.Score-expected) > 1e-6 || r.History["bob"].Lines != 100 {
		t.Fatalf("score %+v", best)
	}
	if fresh.History["bob"].Modules != 1 || fresh.History["bob"].Files != 0 || len(board.Rows[0].Ranking) == 0 {
		t.Fatal("module fallback")
	}
	if err = a.AssignReview(ctx, p.ID, 2, "lead", nil, []string{"writer"}, false); err == nil {
		t.Fatal("self assignment")
	}
	var before []string
	for _, after := range [][]string{{"anna", "bob"}, {"bob"}, nil} {
		if err = a.AssignReview(ctx, p.ID, 2, "lead", before, after, false); err != nil {
			t.Fatal(err)
		}
		before = after
	}
	board, err = a.ReviewBoard(ctx, p.ID, now.Add(time.Hour))
	if err != nil || len(board.Rows[1].Assigned) != 0 || len(board.Rows[1].Audit) != 3 {
		t.Fatal("audit", err)
	}
}

func TestReviewTimes(t *testing.T) {
	now := time.Now().UTC()
	b := ReviewBoard{Config: domain.DefaultReviewConfig(), From: now, To: now.Add(48 * time.Hour), People: map[string]*Reviewer{"anna": {}}}
	p := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 1, State: "opened", AuthorLogin: "me", CreatedAt: now}, EventsOK: true}
	event := func(kind, key string, h int) domain.ReviewEvent {
		return domain.ReviewEvent{Kind: kind, Actor: key, Target: "anna", At: now.Add(time.Duration(h) * time.Hour)}
	}
	p.Events = []domain.ReviewEvent{event("ready", "me", 1), event("assign", "lead", 2), event("review", "me", 2), event("review", "ci[bot]", 2), event("system", "anna", 2), event("discussion", "anna", 2), event("changes", "anna", 3), event("assign", "lead", 5), event("approved", "anna", 7)}
	r := &PullRow{Pull: p, Start: now, Times: map[string]float64{}}
	b.measure(r)
	for k, h := range map[string]int{"assignment": 2, "first": 3, "ready": 2, "response": 1, "approval": 7, "repeat": 2} {
		if r.Times[k] != float64(h*3600) {
			t.Fatalf("%s: %v", k, r.Times)
		}
	}
	if r.Status != "approved" || b.Pending != 0 {
		t.Fatal(r.Status)
	}
	for _, state := range []string{"draft", "merged", "closed"} {
		p.State = state
		p.Draft = state == "draft"
		p.Events = nil
		row := &PullRow{Pull: p, Start: now, Times: map[string]float64{}}
		b.measure(row)
		if row.Active || row.Pending {
			t.Fatal(state)
		}
	}
}
