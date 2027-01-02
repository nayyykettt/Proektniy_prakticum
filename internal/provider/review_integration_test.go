//go:build integration

package provider

import (
	"context"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestPublicReviewSnapshots(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	gh := NewGitHub("https://github.com/go-git/go-billy", "")
	var m domain.PullCache
	rows, err := gh.Pulls(ctx, nil, &m)
	loaded, reviews := 0, 0
	for _, r := range rows {
		if r.FilesOK && r.EventsOK && r.HeadSHA != "" {
			loaded++
		}
		for _, e := range r.Events {
			if e.Kind == "approved" || e.Kind == "changes" {
				if e.ReviewID == 0 || e.Commit == "" {
					t.Fatal("incomplete GitHub review")
				}
				reviews++
			}
		}
	}
	t.Logf("PR %d, complete %d, decisions %d, warning %v", len(rows), loaded, reviews, err)
	if loaded == 0 {
		t.Fatal("no complete public PR")
	}
}
