package domain

import (
	"strings"
	"time"
)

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
	Evidence *ReleaseEvidence `json:"evidence,omitempty"`
	// GitMode is resolved by exact commit SHA.
	GitMode string `json:"-"`
	// Derived from the review journal, including reviews before the reporting window.
	PreReleaseReviewerID int64      `json:"-"`
	Ref                  string     `json:"ref"`
	AuthorID             int64      `json:"author_id"`
	ReleasedAt           time.Time  `json:"released_at"`
	IncidentAt           *time.Time `json:"incident_at"`
	IncidentKind         string     `json:"incident_kind"`
}

type DeliveryData struct {
	TrackedFrom time.Time        `json:"tracked_from"`
	ObservedAt  time.Time        `json:"observed_at"`
	Tasks       []AcceptedTask   `json:"tasks"`
	Reviews     []DeliveryReview `json:"reviews"`
	Changes     []ReleasedChange `json:"changes"`
}

// ReleaseEvidence describes the released revision, without prompts or model output.
// A missing object preserves metadata when a legacy client reports an incident.
type ReleaseEvidence struct {
	Tool          string `json:"tool,omitempty"`
	Mode          string `json:"mode"`
	Risk          string `json:"risk"`
	Tests         string `json:"tests"`
	Security      string `json:"security"`
	ReviewMinutes *int   `json:"review_minutes,omitempty"`
	FixMinutes    *int   `json:"fix_minutes,omitempty"`
}

func (e ReleaseEvidence) Valid() bool {
	if e.Tool != "" && (AITools[e.Tool] == "" || (e.Mode != "agent" && e.Mode != "assisted")) {
		return false
	}
	check := func(v string) bool { return v == "" || v == "passed" || v == "failed" || v == "skipped" }
	minutes := func(v *int) bool { return v == nil || (*v >= 0 && *v <= 1000000) }
	return (e.Mode == "" || e.Mode == "human" || e.Mode == "assisted" || e.Mode == "agent") &&
		(e.Risk == "" || e.Risk == "standard" || e.Risk == "high") && check(e.Tests) && check(e.Security) && minutes(e.ReviewMinutes) && minutes(e.FixMinutes)
}

// AITools limits metadata to coarse categories rather than arbitrary session details.
var AITools = map[string]string{
	"codex": "Codex", "claude_code": "Claude Code", "copilot": "GitHub Copilot", "cursor": "Cursor",
	"devin": "Devin", "gemini": "Gemini", "multiple": "Несколько", "other": "Другой",
}

// GitMode accepts one explicit declaration in the final trailer paragraph.
func GitMode(message string) string {
	message = strings.TrimSpace(strings.ReplaceAll(message, "\r\n", "\n"))
	i := strings.LastIndex(message, "\n\n")
	if i < 0 {
		return ""
	}
	mode := ""
	for _, line := range strings.Split(message[i+2:], "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok || strings.ContainsAny(key, " \t") || key == "" {
			return ""
		}
		if strings.EqualFold(key, "AI-Mode") {
			v := strings.TrimSpace(value)
			if mode != "" || v == "" || !(ReleaseEvidence{Mode: v}).Valid() {
				return ""
			}
			mode = v
		}
	}
	return mode
}
