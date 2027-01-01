package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
)

func offlineProject(t *testing.T) (*env, *user, int64) {
	t.Helper()
	e := newEnv(t)
	owner := e.signup(t, "offline-owner", "owner-password")
	ctx := t.Context()
	u, _, err := e.app.Store.UserByLogin(ctx, "offline-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "team", RepoURL: e.repo, Token: "never-serialize"})
	if err != nil {
		t.Fatal(err)
	}
	return e, owner, p.ID
}

func TestOfflineSnapshot(t *testing.T) {
	e, owner, id := offlineProject(t)
	ctx := t.Context()
	if _, err := e.app.Sync(ctx, id); err != nil {
		t.Fatal(err)
	}
	authors, err := e.app.Store.ListAuthors(ctx, id)
	if err != nil || len(authors) != 1 {
		t.Fatalf("authors: %v %v", authors, err)
	}
	team := domain.Team{Name: "Dev", ProjectID: id, MemberIDs: []int64{authors[0].ID}}
	if err := e.app.Store.SaveTeam(ctx, &team); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := e.app.Store.SaveCommits(ctx, id, []domain.Commit{
		{SHA: "old", AuthorName: "Иван", AuthorEmail: "ivan@corp.ru", Message: "older-message", AuthoredAt: now.AddDate(0, 0, -20)},
		{SHA: "today", AuthorName: "Иван", AuthorEmail: "ivan@corp.ru", Message: "token=private-marker\nprivate-body", AuthoredAt: now},
		{SHA: "bot", AuthorName: "renovate[bot]", AuthorEmail: "bot@corp.ru", Message: "bot-message", AuthoredAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	rows := []*domain.Pull{
		{Body: "private-description", URL: "https://private-host", HeadSHA: "abc", EventsOK: true, Remote: []string{"reviewer"},
			MergeRequest: domain.MergeRequest{IID: 9, Title: "feature", State: "opened", AuthorLogin: "writer", CreatedAt: now.AddDate(0, 0, -20)},
			Events:       []domain.ReviewEvent{{Kind: "review", Actor: "reviewer", URL: "private-event-url", At: now}}},
		{MergeRequest: domain.MergeRequest{IID: 10, Title: "older-pr", State: "closed", CreatedAt: now.AddDate(0, 0, -20)}},
	}
	if err := e.app.Store.SavePulls(ctx, id, rows, domain.PullCache{Warning: "private-warning"}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/projects/%d/offline?days=7", id)
	resp, body := owner.get(path)
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "private, no-store" || resp.Header.Get("X-TeamPulse-View") == "" {
		t.Fatalf("snapshot %d %s", resp.StatusCode, body)
	}
	for _, forbidden := range []string{"never-serialize", "private-", "@corp.ru", "older-", "bot-message", e.repo, owner.csrf} {
		if forbidden != "" && strings.Contains(body, forbidden) {
			t.Fatalf("leak: %q", forbidden)
		}
	}
	var snap struct {
		Project struct {
			ID   int64
			Name string
		}
		Commits []struct {
			Hash  string
			Files []struct{ Path string }
		}
		Authors []struct{ ID int64 }
		Teams   []struct{ Members []int64 }
		Pulls   struct{ Rows []app.PullRow }
		Metrics struct{ Summary struct{ Commits int } }
	}
	if err := json.Unmarshal([]byte(body), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Project.ID != id || len(snap.Commits) != 6 || len(snap.Commits[0].Files) != 2 || snap.Metrics.Summary.Commits != 6 ||
		len(snap.Authors) != 1 || len(snap.Teams) != 1 || len(snap.Teams[0].Members) != 1 || snap.Teams[0].Members[0] != authors[0].ID ||
		len(snap.Pulls.Rows) != 1 || snap.Pulls.Rows[0].HeadSHA != "abc" || !snap.Pulls.Rows[0].Active ||
		len(snap.Pulls.Rows[0].Assigned) != 1 || snap.Pulls.Rows[0].Assigned[0] != "reviewer" {
		t.Fatal("incomplete snapshot", body)
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(body)))
	if resp.Header.Get("ETag") != tag {
		t.Fatal("checksum mismatch")
	}
	check := func(code int) {
		t.Helper()
		req, err := http.NewRequest("GET", e.srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("If-None-Match", tag)
		resp, err := owner.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != code || resp.Header.Get("X-TeamPulse-View") == "" {
			t.Fatalf("conditional fetch: expected %d got %d", code, resp.StatusCode)
		}
	}
	check(304)
	team.Name = "Updated"
	if err := e.app.Store.SaveTeam(ctx, &team); err != nil {
		t.Fatal(err)
	}
	check(200)
	if resp, _ := owner.get(path + "00"); resp.StatusCode != 400 {
		t.Fatal("invalid depth")
	}
	if resp, _ := e.signup(t, "offline-other", "other-password").get(path); resp.StatusCode != 404 {
		t.Fatal("cross-account access")
	}
	if resp, _ := e.newUser(t).get(path); resp.StatusCode != 401 {
		t.Fatal("anonymous access")
	}
	if resp, _ := e.api(t, "GET", path, ""); resp.StatusCode != 403 {
		t.Fatal("service access")
	}
	t.Setenv("TEAMPULSE_DISABLE_OFFLINE", "true")
	if resp, _ := owner.get(path); resp.StatusCode != 403 {
		t.Fatal("offline policy ignored")
	}
}

// Импорт тестовых данных в SQLite выполняется до начала замера.
func TestOfflineLargeSnapshot(t *testing.T) {
	if os.Getenv("TEAMPULSE_TEST_LARGE") == "" {
		t.Skip("set TEAMPULSE_TEST_LARGE=1")
	}
	e, owner, id := offlineProject(t)
	now := time.Now().UTC()
	cs := make([]domain.Commit, 10000)
	for i := range cs {
		c := &cs[i]
		c.SHA = fmt.Sprintf("%040x", i)
		c.AuthoredAt = now.Add(-time.Duration(i) * time.Minute)
		c.AuthorName = fmt.Sprintf("dev%d", i%100)
		c.Message = "feat: change"
		for j := range 5 {
			c.Files = append(c.Files, domain.FileChange{Path: fmt.Sprintf("src/module%d/item%d.go", i%1999, j), Additions: 5, Deletions: 2})
		}
		c.Additions, c.Deletions = 25, 10
	}
	if err := e.app.Store.SaveCommits(t.Context(), id, cs); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	resp, body := owner.get(fmt.Sprintf("/api/projects/%d/offline?days=30", id))
	elapsed := time.Since(start)
	if resp.StatusCode != 200 || strings.Count(body, `"hash":`) != len(cs) {
		t.Fatalf("incomplete response: %d", resp.StatusCode)
	}
	t.Logf("10000 commits, 50000 changes, 9995 paths, 100 authors, GET over loopback: %v, %d bytes", elapsed, len(body))
}
