package domain

import "time"

// TeamMembership represents the interval for which membership was known.
// From is inclusive and To exclusive. Existing teams have no inferred past.
type TeamMembership struct {
	AuthorID int64      `json:"author_id"`
	From     time.Time  `json:"from"`
	To       *time.Time `json:"to,omitempty"`
}

func (m TeamMembership) Contains(t time.Time) bool {
	return !t.Before(m.From) && (m.To == nil || t.Before(*m.To))
}

func (m TeamMembership) Overlaps(p Period) bool {
	return m.From.Before(p.To) && (m.To == nil || m.To.After(p.From))
}

// MemberAt is an event-time predicate, not current roster membership.
func (ds *Dataset) MemberAt(id int64, at time.Time) bool {
	if ds.TeamMemberships == nil {
		return true
	}
	for _, m := range ds.TeamMemberships {
		if m.AuthorID == id && m.Contains(at) {
			return true
		}
	}
	return false
}

// ForMemberships restricts dated entries to observed intervals. PRs and issues
// retain whole evidence (open, merge, review, close times can each have different
// memberships); event-level metrics must call MemberAt separately.
func (ds *Dataset) ForMemberships(members []TeamMembership) *Dataset {
	out := *ds
	out.TeamMemberships = append([]TeamMembership{}, members...)
	out.Commits = nil
	for _, c := range ds.Commits {
		if out.MemberAt(c.AuthorID, c.AuthoredAt) {
			out.Commits = append(out.Commits, c)
		}
	}
	// EarlierChanges contains per-author aggregates without event timestamps.
	// We cannot allocate them to a historical team without inventing evidence.
	out.EarlierChanges = nil
	out.BoardAwards = nil
	for _, award := range ds.BoardAwards {
		if out.MemberAt(award.AuthorID, award.ClosedAt) {
			out.BoardAwards = append(out.BoardAwards, award)
		}
	}
	// Keep the ledger whole for cross-team canonical result deduplication;
	// contribution evaluation checks MemberAt against each result's attribution.
	out.Delivery.Tasks = nil
	for _, task := range ds.Delivery.Tasks {
		if out.MemberAt(task.AuthorID, task.AcceptedAt) {
			out.Delivery.Tasks = append(out.Delivery.Tasks, task)
		}
	}
	out.Delivery.Reviews = nil
	for _, review := range ds.Delivery.Reviews {
		if out.MemberAt(review.AuthorID, review.ReadyAt) {
			out.Delivery.Reviews = append(out.Delivery.Reviews, review)
		}
	}
	out.Delivery.Changes = nil
	for _, c := range ds.Delivery.Changes {
		if out.MemberAt(c.AuthorID, c.ReleasedAt) {
			out.Delivery.Changes = append(out.Delivery.Changes, c)
		}
	}
	return &out
}
