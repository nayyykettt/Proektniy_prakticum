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

// Browser test uses only a fresh temporary database, local Git fixture and
// in-memory cached PRs. No GitHub/T1/Telegram writes or live checkout settings.
func TestGraphDesignBrowser(t *testing.T) {
	chrome := os.Getenv("TEAMPULSE_CHROME_BIN")
	if chrome == "" {
		t.Skip("set TEAMPULSE_CHROME_BIN to a local Chromium executable")
	}
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	t.Setenv("TELEGRAM_BOT_USERNAME", "")
	e := newEnv(t)
	ctx := t.Context()
	e.signup(t, "graph-preview", "preview-1234")
	e.signup(t, "graph-intruder", "preview-1234")
	u, _, err := e.app.Store.UserByLogin(ctx, "graph-preview")
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) domain.Project {
		t.Helper()
		p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: name, RepoURL: e.repo})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.app.Sync(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := create("Orbit PR fixture")
	empty := create("Orbit no active PR")
	if err := e.app.Store.SetSyncState(ctx, empty.ID, domain.SyncFailed, "Ошибка доступа к репозиторию", ""); err != nil {
		t.Fatal(err)
	}
	board := domain.NewBoard()
	board.Columns[0].Cards = []domain.BoardCard{{ID: 4, Title: "Weighted fixture", Points: 2}}
	board.Columns[1].Cards = []domain.BoardCard{{ID: 5, Title: "Unweighted fixture"}}
	board.NextID = 6
	if err := e.app.Store.SaveBoard(ctx, p.ID, board, nil, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pull := func(iid int, title, author, state string, ago time.Duration) *domain.Pull {
		return &domain.Pull{
			MergeRequest: domain.MergeRequest{IID: iid, Title: title, AuthorLogin: author, AuthorName: author, State: state, CreatedAt: now.Add(-ago)},
			Source:       "feature/demo", Target: "main", Updated: now, Fetched: now, FilesOK: true, EventsOK: true,
			Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "main.go", Additions: 5, Deletions: 2, Kind: "M"}}},
		}
	}
	older := pull(10, "Historical merged PR", "Alex", "merged", 72*time.Hour)
	older.Events = []domain.ReviewEvent{{Kind: "approved", Actor: "Boris", At: now.Add(-71 * time.Hour)}}
	active := pull(20, "Active reviewer candidate example", "Writer", "opened", 48*time.Hour)
	active.Changes = append(active.Changes,
		domain.PullFile{FileChange: domain.FileChange{Path: "main_test.go", Kind: "M", Additions: 3}},
	)
	at := now.Add(-60 * time.Hour)
	active.Changes[0].People = map[string]*domain.FileHistory{
		"Alex": {Count: 12, Last: at}, "Boris": {Count: 5, Last: at},
	}
	active.Changes[1].People = map[string]*domain.FileHistory{"Alex": {Count: 4, Last: at}}
	active.History = map[string]*domain.Experience{
		"Alex":   {Files: 2, Commits: 16, Days: 5, Lines: 95, Last: at},
		"Boris":  {Files: 1, Commits: 5, Days: 2, Lines: 33, Last: at},
		"Writer": {Files: 2, Commits: 20, Days: 7, Lines: 100, Last: at},
	}
	recent := pull(30, "New PR without file history", "Newcomer", "opened", time.Hour)
	auto := pull(40, "Проверка валидации формы", "writer", "opened", 2*time.Hour)
	auto.History = map[string]*domain.Experience{"eva": {Files: 1, Last: at}}
	meta := domain.PullCache{Updated: now}
	if err := e.app.Store.SavePulls(ctx, p.ID, []*domain.Pull{older, active, recent, auto}, meta); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.ReviewFlow(ctx, p, u.Login, true, app.FlowRequest{Action: "member", Member: app.Profile{Login: "eva", Name: "Ева"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store.SavePulls(ctx, empty.ID, []*domain.Pull{older}, meta); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", "testdata/design_graph_browser.cjs", e.srv.URL, fmt.Sprint(p.ID), fmt.Sprint(empty.ID), chrome)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	} else {
		t.Logf("%s", out)
	}
	if os.Getenv("TEAMPULSE_NAV_AUDIT") == "baseline" {
		return
	}
	saved, err := e.app.ReviewBoard(ctx, p.ID, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, row := range saved.Rows {
		if row.IID == 20 {
			if row.Mode != "local" || len(row.Assigned) != 1 || row.Assigned[0] != "Alex" {
				t.Fatalf("browser assignment not saved locally: mode=%q assigned=%v", row.Mode, row.Assigned)
			}
			checked++
		}
		if row.IID == 40 {
			if row.Mode != "local" || len(row.Assigned) != 1 || row.Assigned[0] != "eva" || len(row.Audit) != 1 || row.Audit[0].Actor != "TeamPulse" {
				t.Fatalf("auto assignment not saved locally: mode=%q assigned=%v audit=%v", row.Mode, row.Assigned, row.Audit)
			}
			checked++
		}
	}
	if checked != 2 {
		t.Fatal("target PR disappeared")
	}
}
