package domain

import "time"

// ScoreResultEvent is immutable evidence of an owner-attested result or a
// subsequent adjustment. Legacy denotes an award migrated from the old board.
type ScoreResultEvent struct {
	EventKey      string    `json:"event_key"`
	ResultKey     string    `json:"result_key"`
	Role          string    `json:"role,omitempty"`
	Title         string    `json:"title"`
	AuthorID      int64     `json:"author_id"`
	AuthorName    string    `json:"author_name"`
	Points        int       `json:"points"`
	Budget        int       `json:"budget"`
	At            time.Time `json:"at"`
	AttributedAt  time.Time `json:"attributed_at"`
	Evidence      string    `json:"evidence,omitempty"`
	AcceptedBy    int64     `json:"accepted_by,omitempty"`
	PolicyVersion int64     `json:"policy_version,omitempty"`
	CorrectionOf  string    `json:"correction_of,omitempty"`
	PRIDs         []int     `json:"pr_ids,omitempty"`
	Legacy        bool      `json:"legacy,omitempty"`
}
