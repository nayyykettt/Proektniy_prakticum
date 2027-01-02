//go:build reviewui

package server

import (
	"context"
	"fmt"
	"os/exec"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
)

// TestGraphUI exercises the real graph and PR endpoints without requiring Chrome.
func TestGraphUI(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.signup(t, "graph-test", "graph-test-pass")
	u, _, err := e.app.Store.UserByLogin(ctx, "graph-test")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "Graph", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.app.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pulls := []*domain.Pull{
		{
			MergeRequest: domain.MergeRequest{IID: 17, Title: "Partial data", State: "opened", CreatedAt: now.Add(-2 * time.Hour), AuthorLogin: "writer"},
			EventsOK:     true, MissingCommits: true,
		},
		{
			MergeRequest: domain.MergeRequest{IID: 18, Title: "Rename file", State: "opened", CreatedAt: now.Add(-time.Hour), AuthorLogin: "writer"},
			EventsOK:     true, FilesOK: true,
			Changes: []domain.PullFile{
				{FileChange: domain.FileChange{Path: "renamed.go", PreviousPath: "main.go", Kind: "R", Additions: 2}},
				{FileChange: domain.FileChange{Path: "vendor/lib.go", Excluded: true}},
			},
		},
	}
	if err := e.app.Store.SavePulls(ctx, p.ID, pulls, domain.PullCache{Updated: now}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/graph_ui.cjs", e.srv.URL, fmt.Sprint(p.ID))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
