package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/provider"
)

type assignmentGitHub struct {
	provider.GitHubReviews
	pr      domain.Pull
	partial bool
	writes  int
}

func (g *assignmentGitHub) RetryAt() time.Time { return time.Time{} }
func (g *assignmentGitHub) CheckReviewer(_ context.Context, k string, id int64) error {
	if k == "a" && id == 22 || k == "b" && id == 33 {
		return nil
	}
	return errors.New("not a collaborator")
}
func (g *assignmentGitHub) RefreshOne(_ context.Context, iid int, _ *domain.PullCache) (*domain.Pull, error) {
	if iid != g.pr.IID {
		return nil, domain.ErrNotFound
	}
	p := g.pr
	p.Fetched = time.Now().UTC()
	p.Remote = slices.Clone(g.pr.Remote)
	p.Changes = slices.Clone(g.pr.Changes)
	p.Events = slices.Clone(g.pr.Events)
	return &p, nil
}
func (g *assignmentGitHub) Assign(_ context.Context, iid int, before, after []string) error {
	if iid != g.pr.IID || !slices.Equal(before, g.pr.Remote) {
		return domain.ErrConflict
	}
	g.writes++
	now := time.Now().UTC()
	for _, k := range after {
		if !slices.Contains(before, k) {
			g.pr.Remote = append(g.pr.Remote, k)
			g.pr.Events = append(g.pr.Events, domain.ReviewEvent{Kind: "assign", Actor: "lead", Target: k, At: now, ReviewID: int64(100 + g.writes)})
		}
	}
	g.pr.Updated = now
	if g.partial {
		return errors.New("delete failed")
	}
	for _, k := range before {
		if !slices.Contains(after, k) {
			g.pr.Events = append(g.pr.Events, domain.ReviewEvent{Kind: "remove", Actor: "lead", Target: k, At: now, ReviewID: int64(200 + g.writes)})
		}
	}
	g.pr.Remote = slices.Clone(after)
	return nil
}

func TestProviderReviewReconciliation(t *testing.T) {
	for _, partial := range []bool{false, true} {
		title := "success"
		if partial {
			title = "partial"
		}
		t.Run(title, func(t *testing.T) {
			a := newApp(t, true)
			ctx := t.Context()
			tok, err := a.Box.Encrypt("mock")
			if err != nil {
				t.Fatal(err)
			}
			p := domain.Project{Name: "review", RepoURL: "https://github.com/example/repo", TokenEnc: tok}
			if err = a.Store.CreateProject(ctx, &p); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			gh := &assignmentGitHub{pr: domain.Pull{MergeRequest: domain.MergeRequest{IID: 8, Title: "review", State: "opened", CreatedAt: now.Add(-time.Hour), AuthorLogin: "writer"}, Fetched: now, Updated: now, FilesOK: true, EventsOK: true, HeadSHA: "one", Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "main.go", Additions: 30}}}, History: map[string]*domain.Experience{"a": {Files: 1, Last: now}, "b": {Files: 1, Last: now}}}}
			a.NewGitHub = func(repo, token string) provider.GitHubReviews {
				if token != "mock" {
					t.Fatal("missing credentials")
				}
				return gh
			}
			if err = a.Store.SavePulls(ctx, p.ID, []*domain.Pull{&gh.pr}, domain.PullCache{Access: map[string]int64{"a": 22, "b": 33}, GitHub: true, Authenticated: true}); err != nil {
				t.Fatal(err)
			}
			if _, err = a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "assign", IID: 8, Login: "a"}); err != nil {
				t.Fatal(err)
			}
			gh.partial = partial
			_, err = a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "assign", IID: 8, Cycle: 1, Login: "b", Hours: 14, Comment: "test-message"})
			if partial != (err != nil) {
				t.Fatalf("wrong result %v", err)
			}
			if partial {
				f, e := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Tab: "active"})
				if e != nil || f.People["b"].Active != 0 || !f.Rows[0].Confirming {
					t.Fatal("unconfirmed assignment claimed as successful", e)
				}
			}
			if err = a.syncReviewProject(ctx, p); err != nil {
				t.Fatal(err)
			}
			if err = a.reviewTick(ctx, p); err != nil {
				t.Fatal(err)
			}
			f, e := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Tab: "active"})
			if e != nil {
				t.Fatal(e)
			}
			if len(f.Rows) != 1 || f.Rows[0].Confirming || len(f.Rows[0].Cycles) != 2 || f.People["b"].Active != 1 || (f.People["a"].Active != 0) != partial {
				t.Fatalf("failed reconciliation: %+v", f.Rows)
			}
			x := f.Rows[0].Cycles[1]
			if x.Due.Sub(x.Start) != 14*time.Hour || x.Comment != "test-message" || gh.writes != 2 {
				t.Fatalf("incorrect terms after recheck %+v", x)
			}
			gh.pr.Events = append(gh.pr.Events, domain.ReviewEvent{Actor: "b", ReviewID: 999, At: time.Now().UTC(), Kind: "approved", Commit: "one"})
			gh.pr.Remote = slices.DeleteFunc(gh.pr.Remote, func(k string) bool { return k == "b" })
			for range 2 {
				if err = a.RefreshOnePull(ctx, p.ID, 8); err != nil {
					t.Fatal(err)
				}
				if err = a.reviewTick(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			f, e = a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Tab: "done"})
			if e != nil || f.People["b"].Month != 1 || f.People["b"].Active != 0 || gh.writes != 2 || len(f.Stats) != 1 {
				t.Fatal("duplicate completion", e)
			}
		})
	}
}
