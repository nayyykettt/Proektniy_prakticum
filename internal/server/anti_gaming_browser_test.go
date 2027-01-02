//go:build reviewui

package server

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
)

// Complete the real browser workflow in an isolated headless profile, against
// a newly created local database. No production browser, repo, or provider.
func TestAntiGamingBoardBrowser(t *testing.T) {
	chrome := os.Getenv("TEAMPULSE_CHROME_BIN")
	if chrome == "" {
		t.Skip("set TEAMPULSE_CHROME_BIN to local Chromium executable")
	}
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	t.Setenv("TELEGRAM_BOT_USERNAME", "")
	e := newEnv(t)
	ctx := t.Context()
	e.signup(t, "anti-browser", "browser-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "anti-browser")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "Independent browser fixture", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	authors := []domain.Commit{
		{SHA: "one", AuthorName: "Alice", AuthorEmail: "alice@example.test", AuthoredAt: time.Now().Add(-time.Hour)},
		{SHA: "two", AuthorName: "Bob", AuthorEmail: "bob@example.test", AuthoredAt: time.Now().Add(-time.Hour)},
	}
	if err = e.app.Store.SaveCommits(ctx, p.ID, authors); err != nil {
		t.Fatal(err)
	}
	for _, a := range authors {
		if err = e.app.Store.SetAuthorVerified(ctx, p.ID, a.AuthorID, true); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(ctx, "node", "testdata/anti_gaming_browser.cjs", e.srv.URL, chrome, fmt.Sprint(p.ID), fmt.Sprint(authors[0].AuthorID), fmt.Sprint(authors[1].AuthorID))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	} else {
		t.Log(string(out))
	}
	rows, err := e.app.Store.ListScoreResults(ctx, p.ID, time.Now().Add(time.Hour))
	if err != nil || len(rows) != 2 {
		t.Fatalf("Browser didn't accept exactly one shared result: %+v %v", rows, err)
	}
	got := map[int64]int{}
	for _, r := range rows {
		got[r.AuthorID] += r.Points
		if r.Budget != 8 || r.Legacy || r.AcceptedBy != u.ID {
			t.Fatalf("invalid award %+v", r)
		}
	}
	if got[authors[0].AuthorID] != 5 || got[authors[1].AuthorID] != 3 || rows[0].ResultKey != rows[1].ResultKey {
		t.Fatalf("wrong allocation: %+v", rows)
	}
}
