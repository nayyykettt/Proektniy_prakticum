package provider

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"teampulse/internal/domain"
)

func TestGitHubPullCache(t *testing.T) {
	details := 0
	limited := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected credentials")
		}
		if limited {
			w.WriteHeader(429)
			return
		}
		switch r.URL.Path {
		case "/pulls":
			if r.URL.Query().Get("state") == "closed" {
				fmt.Fprint(w, "[]")
				return
			}
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("Link", `<ignored>; rel="next"`)
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprint(w, `[{"number":7,"state":"open","user":{"login":"sam"},"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-02-01T00:00:00Z"}]`)
		case "/pulls/7":
			fmt.Fprint(w, `{"number":7,"title":"one","state":"open","user":{"login":"sam"},"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-02-01T00:00:00Z"}`)
		case "/pulls/7/files":
			details++
			fmt.Fprint(w, `[{"filename":"main.go","status":"modified","additions":7}]`)
		case "/issues/7/timeline":
			fmt.Fprint(w, `[{"event":"commented","actor":{"login":"alex"},"created_at":"2025-01-01T02:00:00Z"},{"event":"reviewed","user":{"login":"sam"},"state":"COMMENTED","submitted_at":"2025-01-01T02:00:00Z"},{"event":"reviewed","user":{"login":"alex"},"state":"APPROVED","submitted_at":"2025-01-01T03:00:00Z"}]`)
		case "/commits":
			fmt.Fprint(w, `[{"author":{"login":"alex"},"commit":{"author":{"email":"a@test"}}}]`)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &GitHub{base: srv.URL, client: srv.Client()}
	var cache domain.PullCache
	var rows []*domain.Pull
	var err error
	for range 2 {
		rows, err = g.Pulls(t.Context(), rows, &cache)
		if err != nil || len(rows) != 1 || len(rows[0].Events) != 1 || rows[0].Events[0].Kind != "approved" || rows[0].Changes[0].Additions != 7 || cache.Accounts["a@test"] != "alex" {
			t.Fatal(rows, err)
		}
	}
	if details != 1 {
		t.Fatal(details)
	}
	one, err := g.RefreshOne(t.Context(), 7, &cache)
	if err != nil || one.Title != "one" || len(one.Events) != 1 || len(one.Changes) != 1 {
		t.Fatal("refresh one", err)
	}
	limited = true
	if _, err := g.RefreshOne(t.Context(), 7, &cache); !errors.Is(err, errQuota) {
		t.Fatal(err)
	}
	rows, err = g.Pulls(t.Context(), rows, &cache)
	if !errors.Is(err, errQuota) || len(rows) != 1 || !rows[0].FilesOK {
		t.Fatal(err)
	}
}

func TestGitHubVerifyAssignment(t *testing.T) {
	assigned := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mock" {
			t.Error("no auth")
		}
		if r.Method == "POST" {
			assigned = true
		}
		if assigned {
			fmt.Fprint(w, `{"users":[{"login":"dev"}]}`)
		} else {
			fmt.Fprint(w, `{"users":[]}`)
		}
	}))
	defer srv.Close()
	g := &GitHub{base: srv.URL, token: "mock", client: srv.Client()}
	if err := g.Assign(t.Context(), 1, nil, []string{"dev"}); err != nil {
		t.Fatal(err)
	}
	if err := g.Assign(t.Context(), 1, nil, nil); err == nil {
		t.Fatal("concurrent assignment")
	}
}

func TestReviewerAccessAndPartialFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/collaborators":
			fmt.Fprint(w, `[{"login":"Dev","id":3,"type":"User"},{"login":"robot","id":4,"type":"Bot"}]`)
		case "/collaborators/dev/permission":
			fmt.Fprint(w, `{"permission":"read","user":{"id":3,"login":"dev","type":"User"}}`)
		case "/pulls/9/requested_reviewers":
			if r.Method == "POST" {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"users":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &GitHub{base: srv.URL, token: "mock", client: srv.Client()}
	var m domain.PullCache
	if e := g.Collaborators(t.Context(), &m); e != nil || len(m.Access) != 1 || m.Access["dev"] != 3 {
		t.Fatal(m.Access, e)
	}
	if g.CheckReviewer(t.Context(), "dev", 3) != nil || g.CheckReviewer(t.Context(), "dev", 8) == nil {
		t.Fatal("account mismatch")
	}
	if g.Assign(t.Context(), 9, nil, []string{"dev"}) == nil {
		t.Fatal("503 treated as success")
	}
}

func TestGitHubKeepsReviewerIfReplacementWasIgnored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			t.Error("removed the previous reviewer before confirming replacement")
		}
		fmt.Fprint(w, `{"users":[{"login":"original","type":"User"},{"login":"ci","type":"Bot"}]}`)
	}))
	defer srv.Close()
	g := &GitHub{base: srv.URL, token: "mock", client: srv.Client()}
	if err := g.Assign(t.Context(), 1, []string{"original"}, []string{"new"}); err == nil {
		t.Fatal("accepted an ignored request")
	}
}
