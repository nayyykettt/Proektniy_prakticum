package server

import (
	"fmt"
	"net/http"
	"strings"
	"teampulse/internal/domain"
	"testing"
	"time"
)

func offlinePullFixture(t *testing.T, e *env, id int64) {
	t.Helper()
	now := time.Now().UTC()
	pr := &domain.Pull{HeadSHA: "abc", MergeRequest: domain.MergeRequest{IID: 9, State: "opened", Title: "Review test", AuthorLogin: "writer", CreatedAt: now}, EventsOK: true, FilesOK: true, Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "main.go", Additions: 5}}}, History: map[string]*domain.Experience{"reviewer": {Files: 1, Last: now}}}
	other := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 10, State: "closed", CreatedAt: now, AuthorLogin: "reviewer"}}
	if err := e.app.Store.SavePulls(t.Context(), id, []*domain.Pull{pr, other}, domain.PullCache{}); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineQueue(t *testing.T) {
	e, owner, id := offlineProject(t)
	other := e.signup(t, "other-offline", "other-password")
	offlinePullFixture(t, e, id)
	path := fmt.Sprintf("/api/projects/%d/offline/9", id)
	body := `{"operation":"d5bdbaec-21c3-47ed-89f0-184d27ec7659","head":"abc","before":[],"after":["reviewer"]}`
	send := func(u *user, csrf, data string, want int) {
		t.Helper()
		req, _ := http.NewRequest("PUT", e.srv.URL+path, strings.NewReader(data))
		req.Header.Set("X-CSRF-Token", csrf)
		resp, err := u.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("got %d want %d", resp.StatusCode, want)
		}
	}
	send(other, other.csrf, body, 404)
	send(owner, "", body, 403)
	send(owner, owner.csrf, strings.Replace(body, "abc", "old", 1), 400)
	send(owner, owner.csrf, body, 204)
	send(owner, owner.csrf, body, 204)
	send(owner, owner.csrf, strings.Replace(body, "reviewer", "another", 1), 409)
	send(owner, owner.csrf, strings.Replace(body, "7659", "7658", 1), 400)
	_, audit, _, _, err := e.app.Store.Pulls(t.Context(), id)
	if err != nil || len(audit) != 1 || audit[0].Mode != "local" {
		t.Fatal(err, audit)
	}
	t.Setenv("TEAMPULSE_DISABLE_OFFLINE", "true")
	send(owner, owner.csrf, body, 403)
	if r, _ := owner.get("/api/offline"); r.StatusCode != 403 {
		t.Fatal(r.Status)
	}
}
