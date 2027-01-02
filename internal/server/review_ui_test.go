//go:build reviewui

package server

import (
	"os/exec"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestReviewUI(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	e := newEnv(t)
	e.signup(t, "review-test", "review-test-pass")
	u, _, err := e.app.Store.UserByLogin(t.Context(), "review-test")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Project{Name: "Review test", OwnerID: u.ID, RepoURL: "local"}
	if err := e.app.Store.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pr := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 32, AuthorLogin: "owner", Title: "Новый фильтр команд", State: "opened", CreatedAt: now.Add(-25 * time.Hour)}, FilesOK: true, EventsOK: true, Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "internal/team/filter.go", Additions: 30}}}, History: map[string]*domain.Experience{"alex": {Files: 1, Last: now}}}
	pr2 := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 33, AuthorLogin: "team", Title: "Обновить правила экспорта метрик", State: "opened", CreatedAt: now.Add(-24 * time.Hour)}, FilesOK: true, EventsOK: true, Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "internal/metrics/score.go", Additions: 100, Deletions: 45}}}, History: map[string]*domain.Experience{"sasha": {Files: 1, Last: now}}}
	pr3 := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 34, AuthorLogin: "team", Title: "Черновик отчёта", State: "opened", CreatedAt: now.Add(-19 * time.Hour)}, Draft: true}
	pr4 := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 35, AuthorLogin: "team", Title: "Проверка с результатом", State: "opened", CreatedAt: now.Add(-24 * time.Hour)}, FilesOK: true, EventsOK: true, Events: []domain.ReviewEvent{{Kind: "assign", Target: "alex", Actor: "team", At: now.Add(-20 * time.Hour)}, {Kind: "approved", Actor: "alex", ReviewID: 18, At: now.Add(-5 * time.Hour)}}}
	if err := e.app.Store.SavePulls(t.Context(), p.ID, []*domain.Pull{pr, pr2, pr3, pr4}, domain.PullCache{Access: map[string]int64{"alex": 1, "sasha": 2}}); err != nil {
		t.Fatal(err)
	}
	// A synced public repository can rank people without publishing requests.
	public := domain.Project{Name: "Preview", OwnerID: u.ID, RepoURL: "https://github.com/example/review"}
	if err := e.app.Store.CreateProject(t.Context(), &public); err != nil {
		t.Fatal(err)
	}
	var commits []domain.Commit
	// Simulate provider-confirmed email→account associations from GitHub's
	// commit metadata, rather than treating a self-declared noreply header
	// as proof of identity. This preserves read-only reviewer recommendations.
	accounts := map[string]string{}
	for _, login := range []string{"alex", "sasha", "ivan", "anna", "mark", "nina"} {
		accounts[login+"@users.noreply.github.com"] = login
		commits = append(commits, domain.Commit{SHA: login, AuthorName: login, AuthorEmail: login + "@users.noreply.github.com", AuthoredAt: now.Add(-48 * time.Hour)})
		pr.History[login] = &domain.Experience{Files: 1, Last: now}
	}
	if err := e.app.Store.SaveCommits(t.Context(), public.ID, commits); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store.SavePulls(t.Context(), public.ID, []*domain.Pull{pr}, domain.PullCache{GitHub: true, Accounts: accounts}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "node", "testdata/review_ui.cjs", e.srv.URL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("DOM test: %v\n%s", err, out)
	}
}
