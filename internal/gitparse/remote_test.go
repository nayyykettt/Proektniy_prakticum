package gitparse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"teampulse/internal/testutil"
)

func TestRejectStaleOrigin(t *testing.T) {
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{"https://old.invalid/repo"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Open(ctx, "https://new.invalid/repo", dir, "test-token", true)
	if err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("ожидался отказ из-за origin, получено %v", err)
	}
}

func TestRejectInsecureGitToken(t *testing.T) {
	_, err := Open(t.Context(), "http://example.invalid/repo", t.TempDir(), "test-token", true)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "https") {
		t.Fatalf("ожидалось требование HTTPS, получено %v", err)
	}
}

type errorResponse struct{ closed bool }

func (r *errorResponse) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusBadGateway, Body: r}, nil
}

func (r *errorResponse) Read([]byte) (int, error) {
	panic("не следует читать тело ошибки Git")
}
func (r *errorResponse) Close() error { r.closed = true; return nil }

func TestDiscardGitErrorBody(t *testing.T) {
	body := new(errorResponse)
	transport := remoteTransport{public: body}
	resp, err := transport.RoundTrip(&http.Request{})
	if err != nil || !body.closed || resp.Body != http.NoBody || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("тело ошибки не отброшено: %v, %v", resp, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGitRetry(t *testing.T) {
	permanent := errors.New("certificate rejected")
	for _, tc := range []struct {
		name, method, path string
		failure            error
		failures, want     int
	}{
		{"refs", "GET", "/info/refs", io.EOF, 2, 3},
		{"pack", "POST", "/git-upload-pack", io.ErrUnexpectedEOF, 1, 2},
		{"push", "POST", "/git-receive-pack", io.EOF, 1, 1},
		{"limit", "GET", "/info/refs", io.EOF, 10, 5},
		{"permanent", "GET", "/info/refs", permanent, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var body io.Reader
				if tc.method == "POST" {
					body = strings.NewReader("pack request")
				}
				req, err := http.NewRequestWithContext(t.Context(), tc.method, "https://example.org"+tc.path, body)
				if err != nil {
					t.Fatal(err)
				}
				calls := 0
				transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Method == "POST" {
						b, err := io.ReadAll(r.Body)
						r.Body.Close()
						if err != nil || string(b) != "pack request" {
							t.Fatal("потеряно тело запроса")
						}
					}
					if calls <= tc.failures {
						return nil, tc.failure
					}
					return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
				})
				_, err = roundTripGit(transport, req)
				if calls != tc.want || (err != nil) != (tc.failures >= tc.want) {
					t.Fatalf("попыток %d, ошибка %v", calls, err)
				}
			})
		})
	}
}

func TestGitHTTPRetry(t *testing.T) {
	for _, tc := range []struct {
		status int
		header string
		want   int
	}{
		{429, "1", 2}, {429, "600", 1}, {503, "", 2}, {401, "", 1}, {403, "", 1}, {404, "", 1},
	} {
		synctest.Test(t, func(t *testing.T) {
			count := 0
			tr := roundTripFunc(func(*http.Request) (*http.Response, error) {
				count++
				res := &http.Response{StatusCode: 200, Header: make(http.Header), Body: http.NoBody}
				if count == 1 {
					res.StatusCode = tc.status
					res.Header.Set("Retry-After", tc.header)
				}
				return res, nil
			})
			req, _ := http.NewRequestWithContext(t.Context(), "GET", "https://example.org/info/refs", nil)
			start := time.Now()
			res, err := roundTripGit(tr, req)
			if err != nil || count != tc.want || (res.StatusCode == 200) != (tc.want == 2) {
				t.Errorf("%+v: %d %v", tc, count, err)
			}
			if tc.header == "1" && time.Since(start) < time.Second {
				t.Fatal("retry too early")
			}
		})
	}
}

// Terminate the client during the very first remote clone, after bare Git
// metadata exists, but before the remote has even advertised its refs.
func TestRecoverKilledFirstClone(t *testing.T) {
	if dir := os.Getenv("TP_TEST_CLONE_DIR"); dir != "" {
		_, err := Open(t.Context(), os.Getenv("TP_TEST_CLONE_URL"), dir, "", true)
		t.Fatalf("child should have been terminated: %v", err)
	}
	gitbin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git HTTP backend not installed")
	}
	repo := testutil.NewRepo(t)
	want := repo.Commit(testutil.FakeCommit{Author: "Test", Email: "example@example.org", When: time.Now(), Message: "one", Files: map[string]string{"one": "first"}})
	backend := &cgi.Handler{Path: gitbin, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(repo.Dir), "GIT_HTTP_EXPORT_ALL=1"}}
	started := make(chan struct{}, 1)
	unblock := make(chan struct{})
	var hold atomic.Bool
	hold.Store(true)
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hold.Load() {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-unblock:
			}
			return
		}
		backend.ServeHTTP(w, r)
	})
	// Keep the same source URL for the resumed attempt.
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer close(unblock)
	url := srv.URL + "/" + filepath.Base(repo.Dir) + "/.git"
	cache := filepath.Join(t.TempDir(), "cache")
	limit, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(limit, os.Args[0], "-test.run=^TestRecoverKilledFirstClone$")
	cmd.Env = append(os.Environ(), "TP_TEST_CLONE_DIR="+cache, "TP_TEST_CLONE_URL="+url)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	select {
	case <-started:
	case <-limit.Done():
		t.Fatal("child never began clone", limit.Err())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected interrupted clone")
	}
	hold.Store(false)
	restored, err := Open(limit, url, cache, "", true)
	if err != nil {
		t.Fatal("retry first clone", err)
	}
	got, err := ResolveRemoteBranch(restored, "")
	if err != nil || got.String() != want {
		t.Fatalf("wrong resumed branch: got=%v err=%v want=%s", got, err, want)
	}
}
