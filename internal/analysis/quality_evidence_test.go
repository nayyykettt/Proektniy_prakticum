package analysis

import (
	"teampulse/internal/metrics"
	"testing"
)

func TestObservedQualityNeedsOutcomeCohortsAndIgnoresCommitProxies(t *testing.T) {
	git := metrics.Snapshot{Summary: metrics.Summary{TestRatio: f(100), LargeCommitShare: f(0), IssueLinkShare: f(100)}}
	if AssessSnapshotQuality(git) != nil {
		t.Fatal("Git proxies must not produce a quality score")
	}
	git.Summary.Regression14Share = f(0)
	git.Summary.ReviewCoverage = f(100)
	git.Summary.MRMerged = 10
	git.Delivery.MatureChanges = 9
	if AssessSnapshotQuality(git) != nil {
		t.Fatal("too small release sample")
	}
	git.Delivery.MatureChanges = 10
	git.Summary.ReviewCoverage = nil
	if AssessSnapshotQuality(git) != nil {
		t.Fatal("missing review evidence scored as success")
	}
	git.Summary.ReviewCoverage = f(50)
	git.ReviewUnknownMR = 1
	if AssessSnapshotQuality(git) != nil || QualityProfile(git, metrics.Snapshot{})[2].Current.Total != 0 {
		t.Fatal("incomplete review metadata must not appear as a completed review cohort")
	}
	git.ReviewUnknownMR = 0
	q := AssessSnapshotQuality(git)
	if q == nil || q.Points != 79 || len(q.Factors) != 2 {
		t.Fatalf("unexpected score: %+v", q)
	}
	git.Summary.TestRatio = f(0)
	git.Summary.LargeCommitShare = f(100)
	git.Summary.IssueLinkShare = f(0)
	q2 := AssessSnapshotQuality(git)
	if q2.Points != q.Points || !q.Comparable(q2) {
		t.Fatalf("commit proxies changed quality: %+v %+v", q, q2)
	}
}
