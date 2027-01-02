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

func TestAnalyticsIntegrityBrowser(t *testing.T) {
	bin := os.Getenv("TEAMPULSE_CHROME_BIN")
	if bin == "" {
		t.Skip("set TEAMPULSE_CHROME_BIN")
	}
	e := newEnv(t)
	ctx := t.Context()
	e.signup(t, "integrity-browser", "preview-1234")
	u, _, err := e.app.Store.UserByLogin(ctx, "integrity-browser")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "Integrity Demo", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-time.Hour)
	var commits []domain.Commit
	for i := 0; i < 6; i++ {
		commits = append(commits, domain.Commit{SHA: fmt.Sprintf("fixture-%d", i), AuthorName: "Fixture Dev", AuthorEmail: "fixture@example.invalid", AuthoredAt: now.Add(time.Duration(i) * time.Minute), Message: "fix: validate #1", Additions: 5, Deletions: 5, FilesChanged: 1, Files: []domain.FileChange{{Path: "test.go", Additions: 5, Deletions: 5}}})
	}
	if err := e.app.Store.SaveCommits(ctx, p.ID, commits); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "node", "testdata/integrity_browser.cjs", e.srv.URL, fmt.Sprint(p.ID), bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	} else {
		t.Log(string(out))
	}
}
