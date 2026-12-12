package domain

import "time"

type AcceptedTask struct {
	IssueIID         int        `json:"issue_iid"`
	CardID           int64      `json:"card_id"`
	AuthorID         int64      `json:"author_id"`
	Title            string     `json:"title"`
	Type             string     `json:"type"`
	Size             string     `json:"size"`
	StartedAt        *time.Time `json:"started_at"`
	AcceptedAt       time.Time  `json:"accepted_at"`
	EffortVerifiedAt *time.Time `json:"effort_verified_at"`
	Work             []TaskWork `json:"work"`
}

// TaskWork records actual development, review or fixes by one person on a task.
type TaskWork struct {
	AuthorID  int64     `json:"author_id"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
}

type DeliveryReview struct {
	Ref        string     `json:"ref"`
	AuthorID   int64      `json:"author_id"`
	ReadyAt    time.Time  `json:"ready_at"`
	ReviewedAt *time.Time `json:"reviewed_at"`
	ReviewerID int64      `json:"reviewer_id"`
}

type ReleasedChange struct {
	Ref          string     `json:"ref"`
	AuthorID     int64      `json:"author_id"`
	ReleasedAt   time.Time  `json:"released_at"`
	IncidentAt   *time.Time `json:"incident_at"`
	IncidentKind string     `json:"incident_kind"`
}

type DeliveryData struct {
	TrackedFrom time.Time        `json:"tracked_from"`
	ObservedAt  time.Time        `json:"observed_at"`
	Tasks       []AcceptedTask   `json:"tasks"`
	Reviews     []DeliveryReview `json:"reviews"`
	Changes     []ReleasedChange `json:"changes"`
}
