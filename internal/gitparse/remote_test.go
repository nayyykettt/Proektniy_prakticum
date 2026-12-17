package gitparse

import (
	"context"
	"net/http"
	"strings"
	"testing"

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
