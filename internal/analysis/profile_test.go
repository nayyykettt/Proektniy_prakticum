package analysis

import (
	"teampulse/internal/metrics"
	"testing"
)

func TestProfileEvidence(t *testing.T) {
	cur := metrics.Snapshot{Delivery: metrics.DeliveryCoverage{MatureChanges: 1, PendingChanges: 1, PendingIncidents: 1}}
	prev := metrics.Snapshot{Delivery: metrics.DeliveryCoverage{MatureChanges: 100}}
	rows := QualityProfile(cur, prev)
	if rows[0].Current.Interval() != "0.0–79.3%" || rows[0].Previous.Interval() != "0.0–3.7%" || rows[1].Current.Low != nil || rows[1].Current.String() != "Нет данных" {
		t.Fatalf("%+v", rows)
	}
	if got := Recommend(cur, nil); len(got) == 0 || got[0].Metric != "regression_14_share" {
		t.Fatalf("%+v", got)
	}
}
