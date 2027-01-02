package domain

import (
	"testing"
	"time"
)

func TestProviderReviewDecisionsAreTemporalAndIndependent(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	merged := start.Add(72 * time.Hour)
	m := MergeRequest{AuthorID: 1, ProviderAuthorID: 101, ReviewsComplete: true, HeadRevision: "v2", CreatedAt: start, MergedAt: &merged,
		Reviews: []Review{
			{AuthorID: 2, Kind: "approved", Revision: "v1", EventKey: "old", At: start.Add(time.Hour)},
			{AuthorID: 3, Kind: "approved", Revision: "v2", EventKey: "new", At: merged.Add(time.Hour)},
			{AuthorID: 4, Kind: "approved", Revision: "v2", EventKey: "alias", ProviderActorID: 101, At: start.Add(2 * time.Hour)},
			{AuthorID: 1, Kind: "approved", Revision: "v2", EventKey: "self", At: start.Add(2 * time.Hour)},
			{AuthorID: 5, Kind: "", Revision: "v2", EventKey: "legacy", At: start.Add(3 * time.Hour)},
		}}
	if got := m.ReviewDecisions(merged); len(got) != 1 {
		t.Fatalf("false decisions: %+v", got)
	}
	if m.IndependentApproval(merged) {
		t.Fatal("no approval of current version")
	}
	r := Review{AuthorID: 2, Kind: "approved", Revision: "v2", EventKey: "new-approval", At: start.Add(25 * time.Hour)}
	m.Reviews = append(m.Reviews, r, r)
	if !m.IndependentApproval(merged) || len(m.ReviewDecisions(merged)) != 2 {
		t.Fatal("valid approval or duplicate")
	}
	if got := m.ReviewDecisions(start.Add(24 * time.Hour)); len(got) != 1 {
		t.Fatal("future evidence in earlier window")
	}
	r.Kind = "dismissed"
	r.At = start.Add(48 * time.Hour)
	r.EventKey = "withdrawn"
	m.Reviews = append(m.Reviews, r)
	if m.IndependentApproval(merged) {
		t.Fatal("withdrawn approval")
	}
	m.Reviews = m.Reviews[:len(m.Reviews)-1]
	m.ReviewsComplete = false
	if len(m.ReviewDecisions(merged)) != 0 || m.IndependentApproval(merged) {
		t.Fatal("partial fetch cannot certify")
	}
}

func TestSymbolicRevisionCannotCertifyMergedHead(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	merged := start.Add(24 * time.Hour)
	m := MergeRequest{AuthorID: 1, CreatedAt: start, MergedAt: &merged, ReviewsComplete: true, HeadRevision: "t1:note:4",
		Reviews: []Review{{AuthorID: 2, Kind: "approved", Revision: "t1:note:4", EventKey: "n1", At: start.Add(time.Hour)}}}
	if known, _, _ := m.ReviewStatus(merged); known || m.IndependentApproval(merged) {
		t.Fatal("a note ID does not identify an actual commit")
	}
	m.HeadRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if known, _, _ := m.ReviewStatus(merged); known || m.IndependentApproval(merged) {
		t.Fatal("unknown review revision is not absence of review")
	}
	m.Reviews[0].Revision = m.HeadRevision
	if known, reviewed, approved := m.ReviewStatus(merged); !known || !reviewed || !approved {
		t.Fatal("exact approval was discarded")
	}
	m.Reviews = append(m.Reviews, Review{AuthorID: 2, Kind: "dismissed", Revision: "t1:note:4", EventKey: "n2", At: start.Add(2 * time.Hour)})
	if m.IndependentApproval(merged) {
		t.Fatal("unknown withdrawal cannot certify prior approval")
	}
}
