package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
)

func TestPullIsolation(t *testing.T) {
	e := newEnv(t)
	owner, other := e.signup(t, "pr-owner", "owner-password"), e.signup(t, "pr-other", "other-password")
	ctx := t.Context()
	u, _, _ := e.app.Store.UserByLogin(ctx, "pr-owner")
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "pull", RepoURL: e.repo, Token: "never-serialize"})
	if err != nil {
		t.Fatal(err)
	}
	pr := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 9, State: "opened", CreatedAt: time.Now(), AuthorLogin: "writer"}, EventsOK: true, Remote: []string{"reviewer"}}
	if err = e.app.Store.SavePulls(ctx, p.ID, []*domain.Pull{pr}, domain.PullCache{}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/projects/%d/pulls", p.ID)
	if resp, body := owner.get(path); resp.StatusCode != 200 || strings.Contains(body, "never-serialize") {
		t.Fatal("invalid board")
	}
	if resp, _ := other.get(path); resp.StatusCode != 404 {
		t.Fatal("access")
	}
	for _, test := range []struct {
		user *user
		csrf string
		code int
	}{{other, other.csrf, 404}, {owner, "", 403}, {owner, owner.csrf, 200}, {owner, owner.csrf, 400}} {
		req, err := http.NewRequest("PUT", e.srv.URL+path+"/9/reviewers", strings.NewReader(`{"Before":["reviewer"],"After":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", test.csrf)
		resp, err := test.user.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != test.code {
			t.Fatalf("got %d want %d", resp.StatusCode, test.code)
		}
	}
}
