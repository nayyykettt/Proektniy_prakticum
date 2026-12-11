package domain

import "time"

type AcceptedTask struct {
	CardID           int64
	AuthorID         int64
	Title            string
	Type             string
	Size             string
	StartedAt        *time.Time
	AcceptedAt       time.Time
	EffortVerifiedAt *time.Time
	Work             []TaskWork
}

// TaskWork records actual development, review or fixes by one person on a task.
type TaskWork struct {
	AuthorID  int64
	StartedAt time.Time
	EndedAt   time.Time
}

type DeliveryReview struct {
	Ref        string
	AuthorID   int64
	ReadyAt    time.Time
	ReviewedAt *time.Time
	ReviewerID int64
}

type ReleasedChange struct {
	Ref          string
	AuthorID     int64
	ReleasedAt   time.Time
	IncidentAt   *time.Time
	IncidentKind string
}

type DeliveryData struct {
	TrackedFrom time.Time
	ObservedAt  time.Time
	Tasks       []AcceptedTask
	Reviews     []DeliveryReview
	Changes     []ReleasedChange
}
