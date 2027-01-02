package metrics

import (
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestDeliveryCohorts(t *testing.T) {
	stamp := func(day, hour int) *time.Time {
		value := at(day, hour)
		return &value
	}
	ds := &domain.Dataset{
		Authors: map[int64]domain.Author{1: {Name: "Алиса"}, 2: {Name: "Борис"}, 3: {Login: "build[bot]"}},
		Delivery: domain.DeliveryData{
			TrackedFrom: at(0, 0), ObservedAt: at(17, 0),
			Tasks: []domain.AcceptedTask{
				{CardID: 1, AuthorID: 1, Type: "Функция", Size: "S", StartedAt: stamp(0, 0), AcceptedAt: at(0, 10),
					EffortVerifiedAt: stamp(8, 0), Work: []domain.TaskWork{
						{AuthorID: 1, StartedAt: at(0, 1), EndedAt: at(0, 3)},
						{AuthorID: 1, StartedAt: at(0, 2), EndedAt: at(0, 4)},
						{AuthorID: 2, StartedAt: at(0, 1), EndedAt: at(0, 2)},
					}},
				{CardID: 2, AuthorID: 1, StartedAt: stamp(1, 0), AcceptedAt: at(2, 6)},
				{CardID: 3, AuthorID: 2, AcceptedAt: at(3, 0)},
				{CardID: 4, AuthorID: 1, AcceptedAt: at(7, 0)},
			},
			Reviews: []domain.DeliveryReview{
				{Ref: "MR1", AuthorID: 1, ReadyAt: at(6, 20), ReviewerID: 2, ReviewedAt: stamp(7, 6)},
				{Ref: "MR2", AuthorID: 1, ReadyAt: at(0, 0), ReviewerID: 3, ReviewedAt: stamp(0, 2)},
				{Ref: "MR3", AuthorID: 1, ReadyAt: at(1, 0)},
			},
			Changes: []domain.ReleasedChange{
				{Ref: "r1", AuthorID: 1, ReleasedAt: at(0, 0), IncidentAt: stamp(14, 0), IncidentKind: "rollback"},
				{Ref: "r2", AuthorID: 1, ReleasedAt: at(1, 0), IncidentAt: stamp(15, 1), IncidentKind: "regression"},
				{Ref: "r3", AuthorID: 1, ReleasedAt: at(6, 0)},
			},
		},
	}
	snap := Compute(WithoutBots(ds), domain.Period{From: at(0, 0), To: at(7, 0)}, Filter{1: true}, DefaultOptions())
	for key, want := range map[string]float64{
		"accepted_per_team_week": 2, "acceptance_median_h": 20, "acceptance_p85_h": 27,
		"human_review_median_h": 10, "reviews_unanswered": 2, "person_hours_per_task": 4,
		"regression_14_share": 50, "human_review_p85_h": 10, "oldest_unanswered_h": 408, "review_within_day_share": 33.33,
	} {
		if got, ok := snap.Summary.Value(key); !ok || got != want {
			t.Errorf("%s = %v (%v), want %v", key, got, ok, want)
		}
	}
	if w := snap.Weekly; len(w) != 1 || w[0].AcceptedTasks == nil || *w[0].AcceptedTasks != 2 {
		t.Errorf("weekly accepted tasks: %+v", w)
	}
	if got := snap.Delivery; got.OldestUnansweredRef != "MR2" || got.ReviewsMature != 3 || got.PendingChanges != 1 || got.VerifiedEffort != 1 || got.MatureChanges != 2 {
		t.Errorf("delivery coverage: %+v", got)
	}
}

func TestReviewWindows(t *testing.T) {
	now := at(2, 0)
	ds := &domain.Dataset{Delivery: domain.DeliveryData{ObservedAt: now,
		Reviews: []domain.DeliveryReview{
			{ReadyAt: at(1, 0), ReviewerID: 2, ReviewedAt: &now},
			{ReadyAt: at(1, 1), ReviewerID: 2, ReviewedAt: &now},
			{ReadyAt: at(0, 1), ReviewerID: 2, ReviewedAt: &now},
		},
		Changes: []domain.ReleasedChange{{ReleasedAt: at(1, 0), IncidentAt: &now, IncidentKind: "rollback"}},
	}, MergeRequests: []domain.MergeRequest{{IID: 42, AuthorID: 1, CreatedAt: at(0, 0), MergedAt: &now, ReviewsComplete: true, HeadRevision: "v1", Reviews: []domain.Review{{AuthorID: 1, At: at(0, 1)}, {AuthorID: 2, At: at(2, 1)}}}}}
	s := Compute(WithoutBots(ds), domain.Period{From: at(0, 0), To: at(3, 0)}, nil, DefaultOptions())
	if s.Delivery.ReviewsMature != 2 || s.Delivery.ReviewsWithinDay != 1 || s.Delivery.PendingIncidents != 1 || s.Summary.Regression14Share != nil || s.Summary.FirstReviewMedianH != nil || len(s.UnreviewedExamples) != 1 {
		t.Fatalf("%+v", s)
	}
}
