package metrics

import (
	"sort"
	"time"

	"teampulse/internal/domain"
)

const DeliveryGroup = "Поставка"

type DeliverySummary struct {
	HumanReviewP85H      *float64 `json:"human_review_p85_h"`
	OldestUnansweredH    *float64 `json:"oldest_unanswered_h"`
	ReviewWithinDayShare *float64 `json:"review_within_day_share"`
	AcceptedPerTeamWeek  *float64 `json:"accepted_per_team_week"`
	AcceptanceMedianH    *float64 `json:"acceptance_median_h"`
	AcceptanceP85H       *float64 `json:"acceptance_p85_h"`
	HumanReviewMedianH   *float64 `json:"human_review_median_h"`
	ReviewsUnanswered    *float64 `json:"reviews_unanswered"`
	PersonHoursPerTask   *float64 `json:"person_hours_per_task"`
	Regression14Share    *float64 `json:"regression_14_share"`
}

type TaskMix struct {
	Type  string `json:"type"`
	Size  string `json:"size"`
	Count int    `json:"count"`
}

type DeliveryCoverage struct {
	ReviewsMature       int        `json:"reviews_mature"`
	ReviewsWithinDay    int        `json:"reviews_within_day"`
	OldestUnansweredRef string     `json:"oldest_unanswered_ref,omitempty"`
	PendingIncidents    int        `json:"pending_incidents"`
	TrackedFrom         *time.Time `json:"tracked_from,omitempty"`
	TaskMix             []TaskMix  `json:"task_mix"`
	AcceptedCount       int        `json:"accepted_count"`
	StartedCount        int        `json:"started_count"`
	VerifiedEffort      int        `json:"verified_effort"`
	ReviewsReady        int        `json:"reviews_ready"`
	MatureChanges       int        `json:"mature_changes"`
	PendingChanges      int        `json:"pending_changes"`
	Regressions         int        `json:"regressions"`
}

func computeDelivery(ds *domain.Dataset, p domain.Period, f Filter, s *Snapshot, get func(int64) *authorAcc) {
	data := ds.Delivery
	observed := data.ObservedAt
	if observed.IsZero() {
		observed = p.To
	}
	cutoff := p.To
	if observed.Before(cutoff) {
		cutoff = observed
	}
	cohort := domain.Period{From: p.From, To: cutoff}
	sm, coverage := &s.Summary.DeliverySummary, &s.Delivery
	var cycle, wait []float64
	var effort float64
	var trackedAccepted int
	mix := map[[2]string]int{}
	weeklyAccepted := map[time.Time]int{}
	eligible := func(id int64) bool { return f.has(id) && !IsBot(ds.Authors[id]) }
	for _, task := range data.Tasks {
		if !cohort.Contains(task.AcceptedAt) || !eligible(task.AuthorID) {
			continue
		}
		coverage.AcceptedCount++
		if task.AuthorID != 0 {
			get(task.AuthorID)
		}
		if !task.AcceptedAt.Before(data.TrackedFrom) {
			trackedAccepted++
		}
		weeklyAccepted[WeekStart(task.AcceptedAt)]++
		mix[[2]string{task.Type, task.Size}]++
		if task.StartedAt != nil && !task.StartedAt.After(task.AcceptedAt) {
			cycle = append(cycle, task.AcceptedAt.Sub(*task.StartedAt).Hours())
		}
		if task.EffortVerifiedAt != nil {
			if h := TaskPersonHours(task.Work, ds.Authors); h > 0 {
				effort += h
				coverage.VerifiedEffort++
			}
		}
	}
	for pair, count := range mix {
		coverage.TaskMix = append(coverage.TaskMix, TaskMix{Type: pair[0], Size: pair[1], Count: count})
	}
	sort.Slice(coverage.TaskMix, func(i, j int) bool {
		a, b := coverage.TaskMix[i], coverage.TaskMix[j]
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return a.Size < b.Size
	})
	coverage.StartedCount = len(cycle)
	sm.AcceptanceMedianH, sm.AcceptanceP85H = median(cycle), percentile(cycle, 0.85)
	if coverage.VerifiedEffort > 0 {
		sm.PersonHoursPerTask = ptr(effort / float64(coverage.VerifiedEffort))
	}

	tracked := func(start time.Time) bool {
		return !data.TrackedFrom.IsZero() && !start.Before(data.TrackedFrom) && start.Before(cutoff)
	}
	for i := range s.Weekly {
		week := &s.Weekly[i]
		n := weeklyAccepted[week.WeekStart]
		start := week.WeekStart
		if start.Before(p.From) {
			start = p.From
		}
		if n > 0 || tracked(start) {
			week.AcceptedTasks = ptr(float64(n))
		}
	}
	start := p.From
	if start.Before(data.TrackedFrom) {
		start = data.TrackedFrom
		if start.Before(cutoff) {
			coverage.TrackedFrom = &start
		}
	}
	if tracked(start) {
		sm.AcceptedPerTeamWeek = ptr(float64(trackedAccepted) * 168 / cutoff.Sub(start).Hours())
	}

	var oldest time.Time
	for _, review := range data.Reviews {
		if !cohort.Contains(review.ReadyAt) || !eligible(review.AuthorID) {
			continue
		}
		coverage.ReviewsReady++
		answered := review.ReviewedAt != nil && review.ReviewerID != 0 && review.ReviewerID != review.AuthorID &&
			!IsBot(ds.Authors[review.ReviewerID]) && !review.ReviewedAt.Before(review.ReadyAt) && !review.ReviewedAt.After(observed)
		age := observed.Sub(review.ReadyAt).Hours()
		if age >= 24 {
			coverage.ReviewsMature++
			if answered && review.ReviewedAt.Sub(review.ReadyAt) <= 24*time.Hour {
				coverage.ReviewsWithinDay++
			}
		}
		if answered {
			wait = append(wait, review.ReviewedAt.Sub(review.ReadyAt).Hours())
		} else if oldest.IsZero() || review.ReadyAt.Before(oldest) || (review.ReadyAt.Equal(oldest) && review.Ref < coverage.OldestUnansweredRef) {
			oldest = review.ReadyAt
			sm.OldestUnansweredH = ptr(age)
			coverage.OldestUnansweredRef = review.Ref
		}
	}
	sm.HumanReviewMedianH = median(wait)
	sm.HumanReviewP85H = percentile(wait, 0.85)
	sm.ReviewWithinDayShare = ratio(coverage.ReviewsWithinDay, coverage.ReviewsMature)
	if coverage.ReviewsReady > 0 {
		sm.ReviewsUnanswered = ptr(float64(coverage.ReviewsReady - len(wait)))
	}

	for _, change := range data.Changes {
		if !cohort.Contains(change.ReleasedAt) || !eligible(change.AuthorID) {
			continue
		}
		mature, incident := ReleaseOutcome(change, observed)
		if !mature {
			if incident {
				coverage.PendingIncidents++
			}
			coverage.PendingChanges++
			continue
		}
		coverage.MatureChanges++
		if incident {
			coverage.Regressions++
		}
	}
	sm.Regression14Share = ratio(coverage.Regressions, coverage.MatureChanges)
}

// TaskPersonHours sums work, counting overlapping intervals once per person.
func TaskPersonHours(work []domain.TaskWork, authors map[int64]domain.Author) float64 {
	work = append([]domain.TaskWork(nil), work...)
	sort.Slice(work, func(i, j int) bool {
		if work[i].AuthorID != work[j].AuthorID {
			return work[i].AuthorID < work[j].AuthorID
		}
		return work[i].StartedAt.Before(work[j].StartedAt)
	})
	var total float64
	var author int64
	var end time.Time
	for _, entry := range work {
		if IsBot(authors[entry.AuthorID]) {
			continue
		}
		if entry.AuthorID != author {
			author, end = entry.AuthorID, time.Time{}
		}
		start := entry.StartedAt
		if start.Before(end) {
			start = end
		}
		if entry.EndedAt.After(start) {
			total += entry.EndedAt.Sub(start).Hours()
			end = entry.EndedAt
		}
	}
	return total
}

// ReleaseOutcome keeps pending incidents separate from completed observation windows.
func ReleaseOutcome(change domain.ReleasedChange, observed time.Time) (bool, bool) {
	deadline := change.ReleasedAt.Add(14 * 24 * time.Hour)
	incident := change.IncidentAt != nil && (change.IncidentKind == "regression" || change.IncidentKind == "rollback") &&
		!change.IncidentAt.Before(change.ReleasedAt) && !change.IncidentAt.After(deadline) && !change.IncidentAt.After(observed)

	return !deadline.After(observed), incident
}
