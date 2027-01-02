package provider

import (
	"teampulse/internal/domain"
	"testing"
	"time"
)

func TestNormalizeGitHubReviewEvidence(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	merged := start.Add(60 * time.Hour)
	p := &domain.Pull{
		MergeRequest: domain.MergeRequest{IID: 1, AuthorLogin: "a", ProviderAuthorID: 1, CreatedAt: start, MergedAt: &merged},
		HeadSHA:      "head", EventsOK: true, FilesOK: true, Changes: []domain.PullFile{{FileChange: domain.FileChange{Additions: 6, Deletions: 1}}},
		Events: []domain.ReviewEvent{
			{Kind: "review", Submitted: true, Actor: "b", ReviewID: 1, At: start.Add(time.Hour)},
			{Kind: "approved", Submitted: true, Actor: "a-renamed", ActorID: 1, ReviewID: 2, At: start.Add(2 * time.Hour)},
			{Kind: "approved", Submitted: true, Actor: "x", ReviewID: 3, At: start.Add(3 * time.Hour)},
			{Kind: "dismissed", Submitted: true, Actor: "b", ActorID: 2, ReviewID: 4, Commit: "head", At: start.Add(24 * time.Hour)},
			{Kind: "dismissed", PreviousResult: "approved", Actor: "lead", ReviewID: 4, At: start.Add(48 * time.Hour)},
		},
	}
	m := NormalizeGitHubPull(p, domain.PullCache{Blocked: map[string]bool{"x": true}})
	if m.HeadRevision != "head" || !m.ReviewsComplete || m.Additions != 6 || m.Deletions != 1 || len(m.Reviews) != 2 || m.Reviews[0].Kind != "approved" || m.Reviews[1].Kind != "dismissed" || m.Reviews[1].AuthorLogin != "b" {
		t.Fatalf("unexpected result: %+v", m)
	}
	p.EventsOK = false
	m = NormalizeGitHubPull(p, domain.PullCache{})
	if m.ReviewsComplete || len(m.Reviews) != 0 {
		t.Fatalf("partial fetch: %+v", m)
	}
}
