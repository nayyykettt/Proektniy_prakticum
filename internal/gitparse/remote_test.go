package gitparse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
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
