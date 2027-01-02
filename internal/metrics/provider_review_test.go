package metrics

import (
	"teampulse/internal/domain"
	"testing"
	"time"
)

func TestNormalizedReviewCoverageAndCount(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	merged := start.Add(48 * time.Hour)
	d := &domain.Dataset{Authors: map[int64]domain.Author{1: {ID: 1}, 2: {ID: 2}}, MergeRequests: []domain.MergeRequest{{
		IID: 1, AuthorID: 1, ReviewsComplete: true, HeadRevision: "head", CreatedAt: start, MergedAt: &merged,
		Reviews: []domain.Review{{AuthorID: 2, At: start.Add(time.Hour), Comments: 500},
			{AuthorID: 2, At: start.Add(2 * time.Hour), Kind: "changes", EventKey: "a", Revision: "head"},
			{AuthorID: 2, At: start.Add(3 * time.Hour), Kind: "approved", EventKey: "b", Revision: "head"},
			{AuthorID: 2, At: merged.Add(time.Hour), Kind: "approved", EventKey: "future", Revision: "head"},
		},
	}}}
	p := domain.Period{From: start, To: start.Add(72 * time.Hour)}
	s := Compute(WithoutBots(d), p, nil, DefaultOptions())
	if s.Summary.ReviewsGiven != 1 || s.Summary.FirstReviewMedianH == nil || *s.Summary.FirstReviewMedianH != 2 || s.Summary.ReviewCoverage == nil || *s.Summary.ReviewCoverage != 100 {
		t.Fatalf("incorrect evidence count %+v", s.Summary)
	}
	d.MergeRequests[0].ReviewsComplete = false
	s = Compute(WithoutBots(d), p, nil, DefaultOptions())
	if s.Summary.ReviewCoverage != nil || len(s.UnreviewedExamples) != 0 || s.Summary.ReviewsGiven != 0 {
		t.Fatalf("partial cohort misclassified %+v", s)
	}
}
