package app

import (
	"context"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"teampulse/internal/domain"
	"teampulse/internal/testutil"
)

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestBranchSnapshot(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, true)
	repo := testutil.NewRepo(t)
	now := time.Now().UTC()
	c := testutil.FakeCommit{Author: "Alex", Email: "a@example.org", When: now.Add(-3 * time.Hour), Message: "feat: one #1", Files: map[string]string{"a.go": "one\n"}}
	old := repo.Commit(c)
	c.Email = "b@example.org"
	c.When = now.Add(-time.Hour)
	c.Message = "feat: two #2"
	c.Files = map[string]string{"b.go": "two\n"}
	tip := repo.Commit(c)
	head, err := repo.Repo.Head()
	requireOK(t, err)
	set := func(name plumbing.ReferenceName, sha string) {
		requireOK(t, repo.Repo.Storer.SetReference(plumbing.NewHashReference(name, plumbing.NewHash(sha))))
	}
	set(plumbing.NewRemoteReferenceName("origin", head.Name().Short()), old)
	project, err := a.CreateProject(ctx, 0, ProjectInput{Name: "audit", RepoURL: repo.Dir})
	requireOK(t, err)
	id := project.ID
	a.Cfg.MaxCommits = 1
	res, err := a.Sync(ctx, id)
	requireOK(t, err)
	if !res.Truncated || res.Status != domain.SyncPartial {
		t.Errorf("неполный импорт: %+v", res)
	}
	_, err = a.Sync(ctx, id)
	requireOK(t, err)
	proj, err := a.Store.GetProject(ctx, id)
	requireOK(t, err)
	if proj.LastSyncedSHA != tip {
		t.Errorf("выбрана устаревшая ветка origin")
	}
	period := DefaultPeriod(30, now)
	d, err := a.Analyze(ctx, id, period, Scope{})
	requireOK(t, err)
	if d.Snapshot.Summary.ActiveAuthors != 2 || d.Snapshot.Summary.Commits != 2 {
		t.Errorf("одноимённые авторы: %+v", d.Snapshot.Authors)
	}
	set(head.Name(), old)
	_, err = a.Sync(ctx, id)
	requireOK(t, err)
	d, err = a.Analyze(ctx, id, period, Scope{})
	requireOK(t, err)
	if d.Snapshot.Summary.Commits != 1 || d.Snapshot.Summary.FilesTracked != 1 || d.Contribution.Total != 0 {
		t.Errorf("остались недостижимые коммиты: %+v", d.Snapshot.Authors)
	}
	set(head.Name(), tip)
	_, err = a.Sync(ctx, id)
	requireOK(t, err)
	d, err = a.Analyze(ctx, id, period, Scope{})
	requireOK(t, err)
	if d.Snapshot.Summary.Commits != 2 || d.Snapshot.Summary.FilesTracked != 2 {
		t.Fatal("не удалось восстановить историю")
	}
}

func TestHumanContribution(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	when := now.Add(-48 * time.Hour)
	period := DefaultPeriod(30, now)
	a := newApp(t, true)
	project, err := a.CreateProject(ctx, 0, ProjectInput{Name: "audit", RepoURL: testutil.NewRepo(t).Dir})
	requireOK(t, err)
	id := project.ID
	var issues []domain.Issue
	for i, login := range []string{"alex", "bob", "renovate[bot]"} {
		issues = append(issues, domain.Issue{IID: i + 1, AssigneeName: "Alex", AssigneeLogin: login, CreatedAt: when, ClosedAt: &now})
	}
	requireOK(t, a.Store.SaveIssues(ctx, id, issues))
	d, err := a.Analyze(ctx, id, period, Scope{})
	requireOK(t, err)
	if d.Snapshot.Summary.IssuesClosed != 2 || d.Contribution.Total != 0 || len(d.Contribution.Scores) != 0 || len(d.Contribution.Provisional) != 2 {
		t.Fatalf("задачи и баллы людей: %+v", d.Contribution.Scores)
	}
	for _, r := range d.Recommendations {
		if r.Title == "Нет активности за период" {
			t.Error("закрытые задачи не замечены")
		}
	}
	aid := d.Contribution.Provisional[0].AuthorID
	personal, err := a.Analyze(ctx, id, period, Scope{AuthorID: aid})
	requireOK(t, err)
	sc := personal.Contribution
	if len(sc.Scores) != 0 || sc.Total != 0 || len(sc.Events) != 0 || len(sc.Provisional) != 1 || sc.Provisional[0].AuthorID != aid || personal.Snapshot.Summary.IssuesClosed != 1 {
		t.Errorf("персональный срез: %+v", sc)
	}
	bot := when.Add(time.Minute)
	human := when.Add(8 * time.Hour)
	merge := when.Add(12 * time.Hour)
	mr := domain.MergeRequest{IID: 1, AuthorName: "Bob", AuthorLogin: "bob", CreatedAt: when, MergedAt: &merge, FirstReviewAt: &bot, HeadRevision: "head", ReviewsComplete: true, Reviews: []domain.Review{{AuthorLogin: "renovate[bot]", At: bot, Kind: "approved", EventKey: "bot-review", Revision: "head"}, {AuthorLogin: "alex", At: human, Kind: "approved", EventKey: "human-review", Revision: "head"}}}
	for _, onlyBot := range []bool{false, true} {
		if onlyBot {
			mr.Reviews = mr.Reviews[:1]
		}
		requireOK(t, a.Store.SaveMergeRequests(ctx, id, []domain.MergeRequest{mr}))
		d, err = a.Analyze(ctx, id, period, Scope{})
		requireOK(t, err)
		sm := d.Snapshot.Summary
		if onlyBot && (sm.FirstReviewMedianH != nil || sm.ReviewsGiven != 0) || !onlyBot && (sm.FirstReviewMedianH == nil || *sm.FirstReviewMedianH != 8 || sm.ReviewsGiven != 1) {
			t.Errorf("ревью, только бот=%v: %+v", onlyBot, sm)
		}
	}
}

func TestOwnershipKeepsEarlierChanges(t *testing.T) {
	ctx := context.Background()
	a := newApp(t, true)
	project, err := a.CreateProject(ctx, 0, ProjectInput{Name: "history", RepoURL: testutil.NewRepo(t).Dir})
	requireOK(t, err)
	now := time.Now().UTC()
	p := DefaultPeriod(7, now)
	mk := func(sha, name string, days, lines int) domain.Commit {
		return domain.Commit{SHA: sha, AuthorName: name, AuthorEmail: name + "@example.org", AuthoredAt: now.AddDate(0, 0, -days), Files: []domain.FileChange{{Path: "app.go", Additions: lines}}}
	}
	requireOK(t, a.Store.SaveCommits(ctx, project.ID, []domain.Commit{
		mk("old", "Alina", 900, 100), mk("bot", "renovate[bot]", 850, 500),
		mk("prior", "Boris", 10, 10), mk("current", "Boris", 2, 3), mk("future", "Boris", -7, 1000),
	}))
	ds, err := a.Store.LoadWindow(ctx, project.ID, p.From.AddDate(-1, 0, 0), p.To, true)
	requireOK(t, err)
	if len(ds.Commits) != 2 || len(ds.EarlierChanges) != 2 {
		t.Fatalf("window: %+v", ds)
	}
	d, err := a.Analyze(ctx, project.ID, p, Scope{})
	requireOK(t, err)
	if len(d.Snapshot.Ownership) != 1 || d.Snapshot.Ownership[0].Name != "Alina" || *d.Snapshot.Summary.ReworkRate != 100 {
		t.Fatalf("потерян ранний вклад: %+v", d.Snapshot)
	}
	personal, err := a.Analyze(ctx, project.ID, p, Scope{AuthorID: ds.Commits[0].AuthorID})
	requireOK(t, err)
	if len(personal.Snapshot.Ownership) != 1 || personal.Snapshot.Ownership[0].Name != "Boris" {
		t.Fatalf("неверный срез: %+v", personal.Snapshot.Ownership)
	}
}
