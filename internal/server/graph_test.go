package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/testutil"
)

func TestGraphHistory(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "graph-owner", "owner-password")
	other := e.signup(t, "graph-other", "other-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "graph-owner")
	if err != nil {
		t.Fatal(err)
	}
	repo := testutil.NewRepo(t)
	commit := func(day int, name string, files map[string]string) {
		repo.Commit(testutil.FakeCommit{Author: name, Email: name + "@example.org", When: time.Date(2024, 1, day, 12, 0, 0, 0, time.UTC), Message: "change", Files: files})
	}
	commit(1, "Alice", map[string]string{"a.go": "one\n", "solo.go": "two\n"})
	wt, err := repo.Repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wt.Move("a.go", "new.go"); err != nil {
		t.Fatal(err)
	}
	commit(2, "Bob", nil)
	commit(3, "Bob", map[string]string{"new.go": "three\n"})
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "graph", RepoURL: repo.Dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.app.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/projects/%d/graph", p.ID)
	if r, b := owner.get(path); r.StatusCode != 200 || !strings.Contains(b, `aria-current="page">Граф`) {
		t.Fatalf("page %d %.200s", r.StatusCode, b)
	}
	if r, _ := other.get("/api" + path); r.StatusCode != 404 {
		t.Fatalf("ownership %d", r.StatusCode)
	}
	get := func(q string) app.Graph {
		t.Helper()
		r, b := owner.get("/api" + path + "?to=2024-01-03&" + q)
		var g app.Graph
		if r.StatusCode != 200 || json.Unmarshal([]byte(b), &g) != nil {
			t.Fatalf("%d %.300s", r.StatusCode, b)
		}
		return g
	}
	g := get("")
	if len(g.Files) != 2 || g.Shared != 1 || g.Authors[0].Name != "Bob" || g.Authors[0].Shared != 1 {
		t.Fatalf("graph %+v", g)
	}
	f := g.Files[0]
	if f.Path != "new.go" || len(f.Edges) != 2 || f.Commits != 3 || f.Edges[0].Commits != 2 || f.Edges[0].Added != 1 || f.Edges[0].Deleted != 1 {
		t.Fatalf("file %+v", f)
	}
	if get("mode=solo").Files[0].Path != "solo.go" || get("mode=shared").Matches != 1 || get("q=BOB").Matches != 1 || get("q=solo").Matches != 1 {
		t.Fatal("filters")
	}
	if limited := get("limit=2"); len(limited.Files) != 1 || limited.Authors[0].Visible || limited.Matches != 2 {
		t.Fatal("limit")
	}
	if get(fmt.Sprintf("author=%d", g.Authors[0].ID)).Matches != 1 || get("from=2024-01-03").Shared != 0 {
		t.Fatal("focus/period")
	}
	if r, _ := owner.get("/api" + path + "?limit=999"); r.StatusCode != 400 {
		t.Fatal("limit validation")
	}
	if err := e.app.Store.MergeAuthors(ctx, p.ID, g.Focus, g.Authors[0].ID); err != nil {
		t.Fatal(err)
	}
	merged := get("")
	if len(merged.Authors) != 1 || merged.Shared != 0 || len(merged.Files[0].Edges) != 1 || merged.Files[0].Edges[0].Commits != 3 {
		t.Fatal("merged authors")
	}
}
