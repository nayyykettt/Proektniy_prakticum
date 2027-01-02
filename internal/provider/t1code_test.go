package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeT1 эмулирует GitLab-совместимый API Т1 Код.
func fakeT1(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits429 atomic.Int32
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("PRIVATE-TOKEN") != "secret" {
				http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/v4/projects/group%2Fapp/merge_requests", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("updated_after") == "" {
			t.Error("ожидался updated_after для инкрементальной загрузки")
		}
		// Две страницы: пагинация по X-Next-Page.
		if r.URL.Query().Get("page") == "1" {
			w.Header().Set("X-Next-Page", "2")
			fmt.Fprint(w, `[{"iid":1,"title":"Parser","state":"merged","created_at":"2026-03-02T09:00:00Z",
				"merged_at":"2026-03-03T09:00:00Z","author":{"username":"ivan","name":"Иван"}}]`)
			return
		}
		fmt.Fprint(w, `[{"iid":2,"title":"WIP","state":"opened","created_at":"2026-03-04T09:00:00Z",
			"author":{"username":"anna","name":"Анна"}}]`)
	}))
	mux.HandleFunc("GET /api/v4/projects/group%2Fapp/merge_requests/1/notes", auth(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
			{"id":4,"body":"added 1 commit","system":true,"created_at":"2026-03-02T09:30:00Z","author":{"username":"ivan"}},
			{"body":"LGTM?","system":false,"created_at":"2026-03-02T09:40:00Z","author":{"username":"ivan"}},
			{"body":"Поправь имя","system":false,"created_at":"2026-03-02T11:00:00Z","author":{"username":"anna","name":"Анна"}},
			{"body":"ещё","system":false,"created_at":"2026-03-02T12:00:00Z","author":{"username":"anna","name":"Анна"}},
			{"id":9,"body":"approved this merge request","system":true,"created_at":"2026-03-02T13:00:00Z","author":{"username":"petr","name":"Пётр"}}]`)
	}))
	mux.HandleFunc("GET /api/v4/projects/group%2Fapp/merge_requests/1/diffs", auth(func(w http.ResponseWriter, r *http.Request) {
		// Первый запрос — 429, клиент должен повторить.
		if hits429.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `[{"diff":"--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,3 @@\n-old\n+new\n+more\n ctx\n"}]`)
	}))
	mux.HandleFunc("GET /api/v4/projects/group%2Fapp/merge_requests/2/notes", auth(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	}))
	mux.HandleFunc("GET /api/v4/projects/group%2Fapp/issues", auth(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"iid":7,"title":"Bug","labels":["bug","backend"],"state":"closed","created_at":"2026-03-01T00:00:00Z",
			"closed_at":"2026-03-02T00:00:00Z","author":{"username":"lead"},"assignees":[{"username":"ivan","name":"Иван"}]}]`)
	}))
	mux.HandleFunc("GET /api/v4/users", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("username") == "ivan" {
			fmt.Fprint(w, `[{"id":42}]`)
			return
		}
		fmt.Fprint(w, `[]`)
	}))
	mux.HandleFunc("PUT /api/v4/projects/group%2Fapp/issues/7", auth(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"assignee_ids":[42]`) {
			t.Errorf("тело запроса назначения: %s", b)
		}
		fmt.Fprint(w, `{}`)
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &hits429
}

func newClient(t *testing.T, srv *httptest.Server, token string) *T1Code {
	c, err := NewT1Code(srv.URL+"/", "group/app", token, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	c.backoff = time.Millisecond
	return c
}

func TestFetchMergeRequests(t *testing.T) {
	srv, hits := fakeT1(t)
	c := newClient(t, srv, "secret")
	mrs, err := c.FetchMergeRequests(context.Background(), time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(mrs) != 2 {
		t.Fatalf("ожидалось 2 MR с двух страниц, got %d", len(mrs))
	}
	mr := mrs[0]
	if mr.Additions != 2 || mr.Deletions != 1 {
		t.Errorf("размер diff: +%d -%d", mr.Additions, mr.Deletions)
	}
	if hits.Load() != 2 {
		t.Errorf("ожидался повтор после 429, запросов: %d", hits.Load())
	}
	// Анна оставила два комментария, но они не являются решениями ревью.
	// Пётр одобрил MR без дополнительных комментариев.
	if len(mr.Reviews) != 1 || mr.Reviews[0].AuthorLogin != "petr" || mr.Reviews[0].Kind != "approved" || mr.Reviews[0].Revision != "t1:note:4" || mr.Comments != 2 {
		t.Fatalf("ревью: %+v comments=%d", mr.Reviews, mr.Comments)
	}
	if mr.FirstReviewAt == nil || mr.FirstReviewAt.Hour() != 13 {
		t.Errorf("первое ревью: %v", mr.FirstReviewAt)
	}
	if mrs[1].Additions != -1 {
		t.Error("для открытого MR размер не запрашивается")
	}
}

func TestFetchMoreThan500MergeRequests(t *testing.T) {
	var notes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/merge_requests"):
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			end := min(page*100, 501)
			if end < 501 {
				w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
			}
			var mrs []apiMR
			at := time.Now().Add(-time.Hour)
			for id := (page-1)*100 + 1; id <= end; id++ {
				mrs = append(mrs, apiMR{IID: id, State: "merged", CreatedAt: at, MergedAt: &at, Author: apiUser{Username: "author"}})
			}
			json.NewEncoder(w).Encode(mrs)
		case strings.HasSuffix(r.URL.Path, "/notes"):
			notes.Add(1)
			fmt.Fprint(w, `[{"body":"review","created_at":"2026-01-01T10:00:00Z","author":{"username":"reviewer"}}]`)
		case strings.HasSuffix(r.URL.Path, "/diffs"):
			fmt.Fprint(w, `[{"diff":"+line\n"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	mrs, err := newClient(t, srv, "").FetchMergeRequests(context.Background(), time.Time{})
	if err != nil || len(mrs) != 501 || notes.Load() != 501 {
		t.Fatalf("MR=%d notes=%d err=%v", len(mrs), notes.Load(), err)
	}
	for _, mr := range mrs {
		if len(mr.Reviews) != 0 || mr.Comments != 1 || mr.Additions != 1 {
			t.Fatalf("детали MR %d потеряны: %+v", mr.IID, mr)
		}
	}
}

func TestFetchIssuesAndAssign(t *testing.T) {
	srv, _ := fakeT1(t)
	c := newClient(t, srv, "secret")
	issues, err := c.FetchIssues(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || issues[0].AssigneeLogin != "ivan" || len(issues[0].Labels) != 2 || issues[0].ClosedAt == nil {
		t.Fatalf("issues: %+v", issues)
	}
	if err := c.AssignIssue(context.Background(), 7, "ivan"); err != nil {
		t.Fatal(err)
	}
	if err := c.AssignIssue(context.Background(), 7, "ghost"); err == nil {
		t.Fatal("ожидалась ошибка для неизвестного пользователя")
	}
}

func TestUnauthorized(t *testing.T) {
	srv, _ := fakeT1(t)
	c := newClient(t, srv, "wrong")
	_, err := c.FetchIssues(context.Background(), time.Time{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("ожидалась APIError 401, got %v", err)
	}
	if !strings.Contains(err.Error(), "токен") {
		t.Errorf("сообщение должно быть понятным: %v", err)
	}
}

func TestServerDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	c := newClient(t, srv, "x")
	if _, err := c.FetchIssues(context.Background(), time.Time{}); err == nil {
		t.Fatal("ожидалась ошибка при 502")
	}
	if _, err := NewT1Code("", "1", "x", nil); err == nil {
		t.Fatal("пустой адрес должен отклоняться")
	}
}

func TestTokenTransport(t *testing.T) {
	for _, base := range []string{"http://example.org", "http://192.168.1.1", "https://user:pass@example.org", "https://example.org/?token=x"} {
		if _, err := NewT1Code(base, "123", "secret", nil); err == nil {
			t.Errorf("unexpected token destination %q", base)
		}
	}
	for _, base := range []string{"https://example.org", "http://127.0.0.1", "http://[::1]"} {
		if _, err := NewT1Code(base, "123", "secret", nil); err != nil {
			t.Errorf("%s: %v", base, err)
		}
	}
}

func TestTokenRedirectWithCustomClient(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("redirect reached another origin")
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer srv.Close()
	_, err := newClient(t, srv, "secret").FetchIssues(context.Background(), time.Time{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusFound {
		t.Fatalf("redirect error: %v", err)
	}
}

func TestInvalidNextPage(t *testing.T) {
	for _, next := range []string{"1", "0", "invalid"} {
		t.Run(next, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("X-Next-Page", next)
				}
				fmt.Fprint(w, "[]")
			}))
			defer srv.Close()
			_, err := newClient(t, srv, "").FetchIssues(context.Background(), time.Time{})
			if err == nil || calls.Load() != 1 {
				t.Fatalf("calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}

func TestT1PullDetailsAndReviewers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/merge_requests"):
			fmt.Fprint(w, `[{"iid":8,"title":"open","state":"opened","source_branch":"fix","target_branch":"main","created_at":"2026-01-01T00:00:00Z","author":{"username":"sam"}}]`)
		case strings.HasSuffix(r.URL.Path, "/notes"):
			fmt.Fprint(w, `[{"body":"hello","author":{"username":"alice"},"created_at":"2026-01-01T01:00:00Z"},{"type":"DiffNote","author":{"username":"alice"},"created_at":"2026-01-01T03:00:00Z"}]`)
		case strings.HasSuffix(r.URL.Path, "/diffs"):
			fmt.Fprint(w, `[{"new_path":"src/foo.go","diff":"+a\n-b\n"}]`)
		case strings.HasSuffix(r.URL.Path, "/commits"):
			fmt.Fprint(w, `[{"id":"abc"}]`)
		case strings.HasSuffix(r.URL.Path, "/users"):
			fmt.Fprint(w, `[{"id":4,"username":"alice","state":"active"}]`)
		case strings.HasSuffix(r.URL.Path, "/merge_requests/8"):
			if r.Method == "PUT" {
				var body struct {
					Reviewers []int `json:"reviewer_ids"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Reviewers) != 1 || body.Reviewers[0] != 4 {
					t.Error("invalid reviewers")
				}
				fmt.Fprint(w, `{"iid":8,"reviewers":[{"username":"alice"}]}`)
			} else {
				fmt.Fprint(w, `{"iid":8,"reviewers":[]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newClient(t, srv, "mock")
	items, err := c.FetchMergeRequests(t.Context(), time.Time{})
	if err != nil || len(items) != 1 {
		t.Fatal(err)
	}
	d := items[0].Details
	if !d.FilesOK || d.Source != "fix" || len(d.Changes) != 1 || d.Changes[0].Additions != 1 || len(d.Events) != 1 || d.Events[0].At.Hour() != 3 {
		t.Fatalf("%+v", d)
	}
	if err = c.Assign(t.Context(), 8, nil, []string{"alice"}); err != nil {
		t.Fatal(err)
	}
}

func TestT1StructuredHeadAndReviewRevision(t *testing.T) {
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/merge_requests"):
			fmt.Fprintf(w, `[{"iid":9,"state":"merged","sha":%q,"created_at":"2026-01-01T00:00:00Z","merged_at":"2026-01-03T00:00:00Z","author":{"username":"owner"}}]`, sha)
		case strings.HasSuffix(r.URL.Path, "/notes"):
			fmt.Fprintf(w, `[{"id":1,"system":true,"body":"approved this merge request","created_at":"2026-01-01T01:00:00Z","author":{"username":"one"}},
			{"id":2,"body":"approved this merge request","commit_id":%q,"created_at":"2026-01-01T02:00:00Z","author":{"username":"two"}},
			{"id":3,"system":true,"body":"approved this merge request","commit_id":%q,"created_at":"2026-01-01T03:00:00Z","author":{"username":"three"}}]`, sha, sha)
		case strings.HasSuffix(r.URL.Path, "/diffs"):
			fmt.Fprint(w, `[]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	mrs, err := newClient(t, srv, "").FetchMergeRequests(t.Context(), time.Time{})
	if err != nil || len(mrs) != 1 {
		t.Fatal(mrs, err)
	}
	m := mrs[0]
	if m.HeadRevision != sha || len(m.Reviews) != 2 || m.Reviews[0].Revision != "t1:initial" || m.Reviews[1].Revision != sha || m.Reviews[1].AuthorLogin != "three" {
		t.Fatalf("expected explicit SHA only on system decision: %+v", m)
	}
	if exactRevision("aabb", sha) != "" || exactRevision(sha, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb") != "" {
		t.Fatal("weak or contradictory version accepted")
	}
}
