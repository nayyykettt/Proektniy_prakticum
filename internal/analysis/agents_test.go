package analysis

import (
	"strings"
	"testing"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
)

func TestAgentCohorts(t *testing.T) {
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	p := domain.Period{From: now.AddDate(0, 0, -30), To: now}
	zero, ten := 0, 10
	release := func(ref, mode, risk string, days int) domain.ReleasedChange {
		return domain.ReleasedChange{AuthorID: 1, Ref: ref, ReleasedAt: now.AddDate(0, 0, -days), PreReleaseReviewerID: 2, Evidence: &domain.ReleaseEvidence{Mode: mode, Risk: risk, Tests: "passed", Security: "passed"}}
	}
	changes := []domain.ReleasedChange{
		release("a", "agent", "high", 14), release("b", "agent", "high", 2), release("c", "human", "high", 20), release("d", "assisted", "standard", 30),
		release("e", "agent", "high", 31), release("f", "human", "standard", 5), release("g", "human", "high", 1), release("x", "agent", "standard", 0),
	}
	changes[0].Evidence.FixMinutes = &zero
	changes[1].Evidence.FixMinutes = &ten
	changes[1].PreReleaseReviewerID = 3
	changes[1].IncidentAt = &now
	changes[1].IncidentKind = "rollback"
	changes[1].Evidence.Security = "failed"
	changes[1].Evidence.Tests = "skipped"
	changes[3].PreReleaseReviewerID = 1
	changes[5].GitMode = "agent"
	changes[6].AuthorID = 2
	ds := &domain.Dataset{Authors: map[int64]domain.Author{1: {ID: 1}, 2: {ID: 2}, 3: {Login: "ci[bot]"}}, Delivery: domain.DeliveryData{ObservedAt: now, Changes: changes}}
	a := AnalyzeAgents(ds, p, metrics.Filter{1: true})
	if a.Total != 5 || a.Labeled != 4 || a.Conflicts != 1 || len(a.Groups) != 5 || len(a.Alerts) != 3 {
		t.Fatalf("%+v", a)
	}
	g := a.Groups[0]
	if g.Mode != "agent" || g.Risk != "high" || g.Verified != 1 || g.Reviewed != 1 || g.Security.Failed != 1 || g.Tests.Skipped != 1 || g.Incidents.Total != 1 || g.Incidents.Count != 0 || g.PendingIncidents != 1 || *g.FixMinutes.Median != 5 || g.ReviewMinutes.Median != nil {
		t.Fatalf("%+v", g)
	}
	if a.Groups[1].Period != "previous" || a.Groups[3].Mode != "" || a.Groups[4].Reviewed != 0 || !strings.Contains(a.Alerts[0].Reason, "откат") {
		t.Fatalf("%+v", a)
	}
}

func TestAgentGitOnly(t *testing.T) {
	now := time.Now()
	ds := &domain.Dataset{Authors: map[int64]domain.Author{3: {Login: "ci[bot]"}}}
	for _, msg := range []string{"mentions AI-Mode: agent", "fix\n\nAI-Mode: unknown", "fix\n\nAI-Mode: human\nAI-Mode: agent", "fix\n\nAI-Mode: human", "fix\r\n\r\nAI-Mode: assisted\r\nSigned-off-by: A", "fix\n\nAI-Mode: agent"} {
		ds.Commits = append(ds.Commits, domain.Commit{AuthorID: 1, AuthoredAt: now, Message: msg})
	}
	ds.Commits[5].AuthorID = 3
	a := AnalyzeAgents(ds, domain.Period{From: now, To: now.Add(time.Hour)}, nil)
	if a.Git != (GitModes{Agent: 1, Assisted: 1, Human: 1, Unknown: 3}) || len(a.Groups) != 0 {
		t.Fatalf("%+v", a)
	}
}

func TestAgentToolsAndRisk(t *testing.T) {
	now := time.Now()
	p := domain.Period{From: now.AddDate(0, 0, -30), To: now}
	ds := &domain.Dataset{Delivery: domain.DeliveryData{ObservedAt: now}}
	for _, ev := range []domain.ReleaseEvidence{
		{Mode: "agent", Tool: "codex", Risk: "high"},
		{Mode: "agent", Tool: "codex", Risk: "standard"},
		{Mode: "agent", Tool: "copilot", Risk: "standard"},
	} {
		ds.Delivery.Changes = append(ds.Delivery.Changes, domain.ReleasedChange{ReleasedAt: p.From, Evidence: &ev})
	}
	a := AnalyzeAgents(ds, p, nil)
	if len(a.Groups) != 3 || a.Groups[1].Label() != "Агент · Codex · обычный · сейчас" || a.Groups[2].Tool != "copilot" || a.Groups[2].Tests.Unknown != 1 {
		t.Fatalf("%+v", a)
	}
}
