package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"teampulse/internal/gitparse"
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
	commit(4, "Alice", map[string]string{"new.go": "later\n", "asset.bin": "\x00abc", "large.txt": strings.Repeat("x", 270000)})
	if _, err := wt.Remove("solo.go"); err != nil {
		t.Fatal(err)
	}
	commit(5, "Bob", nil)
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "graph", RepoURL: repo.Dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.app.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/projects/%d/graph", p.ID)
	page, markup := owner.get(path)
	if page.StatusCode != 200 || !strings.Contains(markup, `aria-current="page">Граф PR`) {
		t.Fatalf("page %d %.200s", page.StatusCode, markup)
	}
	renderer := strings.Index(markup, "/static/graph-render.js?v=")
	if renderer < 0 || strings.Index(markup, "/static/graph.js?v=") <= renderer {
		t.Fatal("отрисовка графа должна загружаться перед обработчиками")
	}
	if r, _ := other.get("/api" + path); r.StatusCode != 404 {
		t.Fatalf("ownership %d", r.StatusCode)
	}
	treeURL := "/api" + path + "/tree"
	if r, _ := other.get(treeURL); r.StatusCode != 404 {
		t.Fatalf("tree ownership %d", r.StatusCode)
	}
	r, treeBody := owner.get(treeURL)
	var tree app.RepositoryTree
	if r.StatusCode != 200 || json.Unmarshal([]byte(treeBody), &tree) != nil || tree.Matches != 3 || strings.Join(tree.Paths, ",") != "asset.bin,large.txt,new.go" {
		t.Fatalf("tree %d %s", r.StatusCode, treeBody)
	}
	r, treeBody = owner.get(treeURL + "?path=new.go&sha=" + tree.SHA)
	var snapshot gitparse.Preview
	if r.StatusCode != 200 || json.Unmarshal([]byte(treeBody), &snapshot) != nil || snapshot.Content != "later\n" {
		t.Fatalf("snapshot %d %s", r.StatusCode, treeBody)
	}
	r, treeBody = owner.get(treeURL + "?q=E&offset=1&limit=1")
	if r.StatusCode != 200 || json.Unmarshal([]byte(treeBody), &tree) != nil || strings.Join(tree.Paths, ",") != "large.txt" {
		t.Fatalf("page %d %s", r.StatusCode, treeBody)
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
	if f.LastAuthor != g.Authors[0].ID || f.LastSHA == "" || f.LastPath != "new.go" {
		t.Fatalf("last change %+v", f)
	}
	previewURL := func(sha, name string) string {
		return "/api" + path + "/file?sha=" + sha + "&path=" + url.QueryEscape(name)
	}
	preview := func(file *app.GraphFile) gitparse.Preview {
		t.Helper()
		r, b := owner.get(previewURL(file.LastSHA, file.LastPath))
		var out gitparse.Preview
		if r.StatusCode != 200 || json.Unmarshal([]byte(b), &out) != nil {
			t.Fatalf("preview %d %.100s", r.StatusCode, b)
		}
		return out
	}
	if v := preview(f); v.Content != "three\n" || v.Message != "change" || v.Changes != "- one\n+ three\n" {
		t.Fatalf("historical version %+v", v)
	}
	if r, _ := other.get(previewURL(f.LastSHA, f.Path)); r.StatusCode != 404 {
		t.Fatal("preview ownership")
	}
	if r, _ := owner.get(previewURL(f.LastSHA, "solo.go")); r.StatusCode != 404 {
		t.Fatal("unrelated file")
	}
	_, body := owner.get("/api" + path + "?to=2024-01-05")
	var latest app.Graph
	if err := json.Unmarshal([]byte(body), &latest); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{"asset.bin": "binary", "large.txt": "truncated", "solo.go": "deleted", "new.go": "ok"}
	for _, file := range latest.Files {
		v := preview(file)
		if v.Status != statuses[file.Path] {
			t.Fatalf("%s: %s", file.Path, v.Status)
		}
		delete(statuses, file.Path)
	}
	if len(statuses) != 0 {
		t.Fatal(statuses)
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
