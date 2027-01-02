package app

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"teampulse/internal/domain"
)

// Completing every PR before taking the next one used to give the first
// reviewer an experience bonus without accounting for the work just done.
func TestFlowDistributionAfterEveryCompletion(t *testing.T) {
	const n = 50
	a, p := reviewFixture(t, n)
	ctx := t.Context()
	pulls, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i, pr := range pulls {
		b, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{View: "list"})
		if err != nil || len(b.Rows) == 0 || len(b.Rows[0].Choices) != 2 {
			t.Fatal("queue", i, err)
		}
		login := b.Rows[0].Choices[0].Login
		if math.Abs(b.People["a"].CompletedUnits-b.People["b"].CompletedUnits) > .5 {
			t.Fatalf("unbalanced after %d decisions", i)
		}
		if _, err = a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "assign", IID: pr.IID, Login: login}); err != nil {
			t.Fatal(err)
		}
		pr.Events = []domain.ReviewEvent{{Kind: "approved", Submitted: true, Actor: login, ReviewID: int64(1000 + i), At: time.Now().UTC()}}
		pr.Fetched = time.Now().UTC()
		if err = a.Store.SavePulls(ctx, p.ID, []*domain.Pull{pr}, meta); err != nil {
			t.Fatal(err)
		}
	}
	b, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{View: "analytics"})
	if err != nil || b.Counts["done"] != n || b.People["a"].Month != n/2 || b.People["b"].Month != n/2 || len(b.Stats) != n {
		t.Fatal("distribution of completed reviews", b.Counts, err)
	}
}

func TestRankingCountsAvailabilityAndActualDecisions(t *testing.T) {
	a, p := reviewFixture(t, 2)
	ctx := t.Context()
	rows, _, _, m, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC()
	rows[0].Events = []domain.ReviewEvent{
		{Kind: "review", Actor: "a", ReviewID: 9, At: t0.Add(-40 * time.Minute)},
		{Kind: "approved", Actor: "b", ReviewID: 10, At: t0.Add(-30 * time.Minute)},
		{Kind: "dismissed", Actor: "lead", ReviewID: 10, At: t0.Add(-29 * time.Minute)},
	}
	if err = a.Store.SavePulls(ctx, p.ID, rows, m); err != nil {
		t.Fatal(err)
	}
	b, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{IID: 2})
	if err != nil || len(b.Rows) != 1 {
		t.Fatal(err)
	}
	for _, c := range b.Rows[0].Choices {
		if c.Reviews != 0 {
			t.Fatal("comments and revoked decisions must not count as experience")
		}
		for _, x := range c.Parts {
			if x < 0 || x > 1 || math.IsNaN(x) {
				t.Fatal("unnormalized factor", x)
			}
		}
	}
	w := Workload{Limit: 6, Count: 3, Week: 3, Month: 5, CompletedUnits: 9, WeekUnits: 6, Days: 30, WeekDays: 7}
	original := w.recentLoad()
	w.Days, w.WeekDays = 12, 3
	if w.recentLoad() <= original {
		t.Fatal("availability ignored")
	}
	recent := w.recentLoad()
	w.WeekUnits, w.CompletedUnits = 2, 4
	if w.recentLoad() >= recent {
		t.Fatal("size ignored")
	}
}

func TestRankingOnExistingDirectory(t *testing.T) {
	a, p := reviewFixture(t, 1)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	changes := []domain.Commit{
		{SHA: "a", AuthorEmail: "a@users.noreply.github.com", AuthorName: "A", AuthoredAt: now.Add(-time.Hour), Files: []domain.FileChange{{Path: "server/router.go", Additions: 20}}},
		{SHA: "b", AuthorEmail: "b@users.noreply.github.com", AuthorName: "B", AuthoredAt: now.Add(-time.Hour), Files: []domain.FileChange{{Path: "server/other.go", Additions: 12}}},
	}
	if err := a.Store.SaveCommits(ctx, p.ID, changes); err != nil {
		t.Fatal(err)
	}
	pr := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 1, State: "opened", AuthorLogin: "author", CreatedAt: now}, FilesOK: true, EventsOK: true, Changes: []domain.PullFile{
		{FileChange: domain.FileChange{Path: "server/router.go", Kind: "modified", Additions: 42}},
		{FileChange: domain.FileChange{Path: "server/example.pb.go", Additions: 1500}},
	}}
	meta := domain.PullCache{GitHub: true, Access: map[string]int64{"a": 23, "b": 24}, Accounts: map[string]string{"a@users.noreply.github.com": "a", "b@users.noreply.github.com": "b"}}
	if err := a.indexPulls(ctx, p.ID, []*domain.Pull{pr}, meta); err != nil {
		t.Fatal(err)
	}
	if pr.DirectoryHistory["a"].Files != 0 || pr.DirectoryHistory["b"].Files != 1 {
		t.Fatal("double credit", pr.DirectoryHistory)
	}
	if err := a.Store.SavePulls(ctx, p.ID, []*domain.Pull{pr}, meta); err != nil {
		t.Fatal(err)
	}
	board, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{})
	if err != nil {
		t.Fatal(err)
	}
	r := board.Rows[0]
	if len(r.Choices) != 2 || r.Size.TotalAdded != 1542 || r.Size.Added != 42 || r.Choices[0].Login != "a" || r.Choices[1].Files != 0 || r.Choices[1].Modules != 1 {
		t.Fatalf("file vs directory %+v %+v", r.Size, r.Choices)
	}
	copy := *pr
	copy.Changes = slices.Clone(pr.Changes)
	if !sameReviewFiles(pr, &copy) {
		t.Fatal("unchanged files")
	}
	copy.Changes[0].Additions++
	if sameReviewFiles(pr, &copy) {
		t.Fatal("reused changed file")
	}
}

func BenchmarkReviewPage(b *testing.B) {
	a, p := reviewFixture(b, 1000)
	ctx := b.Context()
	pulls, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < 48; i++ {
		k := fmt.Sprintf("dev%d", i)
		meta.Access[k] = int64(101 + i)
		for _, pr := range pulls {
			pr.History[k] = &domain.Experience{Files: 1, Last: now}
		}
	}
	if err = a.Store.SavePulls(ctx, p.ID, pulls, meta); err != nil {
		b.Fatal(err)
	}
	q := FlowRequest{View: "list", Page: 7}
	if _, err = a.ReviewFlow(ctx, p, "admin", true, q); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		page, err := a.ReviewFlow(ctx, p, "admin", true, q)
		if err != nil || len(page.Rows) != 25 || page.Total != 1000 {
			b.Fatal(err)
		}
		body, err := json.Marshal(page)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(len(body)), "response-bytes")
	}
}

func TestAssignmentReusesPullSnapshotUntilSync(t *testing.T) {
	a, p := reviewFixture(t, 1)
	ctx := t.Context()
	read := func() *reviewSnapshot {
		s, err := a.reviewSnapshot(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := read()
	if _, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "assign", IID: 1, Login: "a"}); err != nil {
		t.Fatal(err)
	}
	after := read()
	if len(before.audit) != 0 || len(after.audit) != 1 || before.pulls[0] != after.pulls[0] {
		t.Fatal("assignment should only replace the audit log")
	}
	pr := *after.pulls[0]
	pr.Title = "updated"
	if err := a.Store.SavePulls(ctx, p.ID, []*domain.Pull{&pr}, after.meta); err != nil {
		t.Fatal(err)
	}
	if fresh := read(); fresh.pulls[0].Title != pr.Title || len(fresh.audit) != 1 {
		t.Fatal("stale snapshot after sync")
	}
}
