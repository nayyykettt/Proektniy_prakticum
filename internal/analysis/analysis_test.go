package analysis

import (
	"testing"

	"teampulse/internal/metrics"
)

func f(v float64) *float64 { return &v }

func TestAssessQuality(t *testing.T) {
	if score := AssessQuality(metrics.Summary{}); score != nil {
		t.Fatalf("без данных оценка должна отсутствовать: %+v", score)
	}
	withReview := metrics.Summary{TestRatio: f(80), ReviewCoverage: f(60), MessageQuality: f(100),
		ReworkRate: f(20), LargeCommitShare: f(10), IssueLinkShare: f(0)}
	if score := AssessQuality(withReview); score.Points != 75 || len(score.Factors) != 6 {
		t.Fatalf("ожидается 75 по шести метрикам: %+v", score)
	}
	withReview.ReviewCoverage = nil
	if score := AssessQuality(withReview); score.Points != 80 || len(score.Factors) != 5 {
		t.Fatalf("без MR веса должны быть пересчитаны, ожидается 80: %+v", score)
	}
	if score := AssessQuality(metrics.Summary{TestRatio: f(0), ReworkRate: f(100)}); score.Points != 0 {
		t.Fatalf("нулевая оценка при наличии данных: %+v", score)
	}
}

func TestTrends(t *testing.T) {
	cur := metrics.Summary{Commits: 110, MRLeadTimeMedianH: f(10), TestRatio: f(20), BusFactor: 2}
	prev := metrics.Summary{Commits: 100, MRLeadTimeMedianH: f(20), TestRatio: f(40), BusFactor: 2}
	got := map[string]Trend{}
	for _, tr := range Trends(cur, prev) {
		got[tr.Key] = tr
	}
	cases := map[string]Verdict{
		"commits":               Changed,  // нейтральная метрика
		"mr_lead_time_median_h": Improved, // меньше — лучше
		"test_ratio":            Worsened,
		"bus_factor":            Stable,
		"rework_rate":           NoData,
	}
	for k, want := range cases {
		if got[k].Verdict != want {
			t.Errorf("%s: got %s, want %s", k, got[k].Verdict, want)
		}
	}
	if d := got["mr_lead_time_median_h"].DeltaPct; d == nil || *d != -50 {
		t.Errorf("delta: %v", d)
	}
}

func TestRecommend(t *testing.T) {
	s := metrics.Snapshot{
		Summary: metrics.Summary{Commits: 50, BusFactor: 1, FilesTracked: 40, MRMerged: 10,
			MRLeadTimeMedianH: f(100), ReviewCoverage: f(40), TestRatio: f(5), OffHoursShare: f(30)},
		Ownership: []metrics.OwnerShare{{Name: "Иван", Share: 80}},
		Authors:   []metrics.AuthorStats{{Name: "Иван", Commits: 40, OffHoursShare: f(35)}},
	}
	recs := Recommend(s, nil)
	if len(recs) == 0 || recs[0].Severity != Critical || recs[0].Metric != "bus_factor" {
		t.Fatalf("первой должна быть критичная рекомендация по bus factor: %+v", recs)
	}
	seen := map[string]bool{}
	for _, r := range recs {
		seen[r.Metric] = true
	}
	for _, m := range []string{"mr_lead_time_median_h", "review_coverage", "test_ratio", "off_hours_share", "mr_merged"} {
		if !seen[m] {
			t.Errorf("нет рекомендации по %s", m)
		}
	}

	empty := Recommend(metrics.Snapshot{}, nil)
	if len(empty) != 1 || empty[0].Metric != "commits" {
		t.Fatalf("пустой период: %+v", empty)
	}
}
