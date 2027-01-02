package app

import (
	"teampulse/internal/domain"
	"testing"
	"time"
)

func TestReviewExperienceWeakScopedAndRevoked(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := &domain.Pull{
		MergeRequest: domain.MergeRequest{IID: 1, CreatedAt: t0, AuthorLogin: "author"},
		FilesOK:      true, EventsOK: true,
		Changes: []domain.PullFile{
			{FileChange: domain.FileChange{Path: "api/handler.go"}},
			{FileChange: domain.FileChange{Path: "infra/storage.go"}},
		},
		Events: []domain.ReviewEvent{
			{ReviewID: 1, Kind: "approved", Actor: "a", Path: "api/handler.go", At: t0.Add(time.Hour)},
			{ReviewID: 1, Kind: "approved", Actor: "a", Path: "api/handler.go", At: t0.Add(2 * time.Hour)},
			{ReviewID: 2, Kind: "approved", Actor: "b", At: t0.Add(3 * time.Hour)},
			{ReviewID: 3, Kind: "review", Actor: "c", At: t0.Add(3 * time.Hour)},
			{ReviewID: 1, Kind: "dismissed", Actor: "lead", At: t0.Add(4 * time.Hour)},
		},
	}
	idx := buildReviewIndex([]*domain.Pull{p})
	now := t0.Add(3 * time.Hour)
	if n, s, w := idx.experience([]string{"api"}, "a", 5, now); n != 1 || s != 1 || w != 1 {
		t.Fatal(n, s, w)
	}
	if n, s, w := idx.experience([]string{"infra"}, "a", 5, now); n != 1 || s != 0 || w != .25 {
		t.Fatal(n, s, w)
	}
	if n, s, w := idx.experience([]string{"api", "infra"}, "a", 5, now); n != 1 || s != 1 || w != 1 {
		t.Fatal(n, s, w)
	}
	if n, _, _ := idx.experience([]string{"api"}, "a", 5, t0.Add(5*time.Hour)); n != 0 {
		t.Fatal("withdrawn credit")
	}
	if n, s, w := idx.experience([]string{"api", "infra"}, "b", 5, t0.Add(5*time.Hour)); n != 1 || s != 0 || w != .25 {
		t.Fatal(n, s, w)
	}
	if n, _, _ := idx.experience([]string{"api"}, "c", 5, t0.Add(5*time.Hour)); n != 0 {
		t.Fatal("comments classified as decisions")
	}
}

func TestReviewerIdentityRequiresObservedAccountLink(t *testing.T) {
	a := domain.Author{ID: 7, Email: "someone@users.noreply.github.com"}
	if got := authorKey(a, domain.PullCache{GitHub: true}); got != "git:7" {
		t.Fatalf("email suffix used to assign developer identity: %q", got)
	}
	if got := authorKey(a, domain.PullCache{Accounts: map[string]string{a.Email: "confirmed"}}); got != "confirmed" {
		t.Fatalf("provider association ignored: %q", got)
	}
}
