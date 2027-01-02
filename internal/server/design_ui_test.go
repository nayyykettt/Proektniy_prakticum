//go:build reviewui

package server

import (
	"os/exec"
	"testing"

	"teampulse/internal/app"
	"teampulse/internal/domain"
)

func TestDesignUI(t *testing.T) {
	e := newEnv(t)
	e.signup(t, "preview", "preview-1234")
	user, _, err := e.app.Store.UserByLogin(t.Context(), "preview")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(t.Context(), user.ID, app.ProjectInput{Name: "Orbit API", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.app.Sync(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.app.Store.SaveTeam(t.Context(), &domain.Team{ProjectID: p.ID, Name: "Backend"}); err != nil {
		t.Fatal(err)
	}
	for _, extra := range []domain.Project{
		{OwnerID: user.ID, Name: "Orbit Web", RepoURL: "https://github.com/team/orbit-web.git", Provider: domain.ProviderNone, Branch: "main"},
		{OwnerID: user.ID, Name: "Orbit Mobile", RepoURL: "https://example.org/team/orbit-mobile.git", Provider: domain.ProviderT1Code},
	} {
		if err := e.app.Store.CreateProject(t.Context(), &extra); err != nil {
			t.Fatal(err)
		}
	}
	board := domain.NewBoard()
	board.Columns[0].Label = "review"
	board.Columns[0].Cards = []domain.BoardCard{{ID: 4, Title: "Review"}}
	board.NextID = 5
	if err = e.app.Store.SaveBoard(t.Context(), p.ID, board, nil, nil); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("node", "testdata/design_ui.cjs", e.srv.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
