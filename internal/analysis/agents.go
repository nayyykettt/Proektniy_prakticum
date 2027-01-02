package analysis

import (
	"fmt"
	"sort"
	"strings"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
)

type GitModes struct {
	Agent    int `json:"agent"`
	Assisted int `json:"assisted"`
	Human    int `json:"human"`
	Unknown  int `json:"unknown"`
}

func (g GitModes) String() string {
	return fmt.Sprintf("Коммиты за период по AI-Mode · агент %d, с ИИ %d, без ИИ %d, без однозначной метки %d.", g.Agent, g.Assisted, g.Human, g.Unknown)
}

type AgentProfile struct {
	Git       GitModes       `json:"git"`
	Total     int            `json:"total"`
	Labeled   int            `json:"labeled"`
	FromGit   int            `json:"from_git"`
	Conflicts int            `json:"conflicts"`
	Groups    []AgentGroup   `json:"groups"`
	Alerts    []ReleaseAlert `json:"alerts,omitempty"`
}
type ReleaseAlert struct {
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}
type AgentGroup struct {
	Tool             string     `json:"tool,omitempty"`
	Mode             string     `json:"mode"`
	Risk             string     `json:"risk"`
	Period           string     `json:"period"`
	Total            int        `json:"total"`
	Reviewed         int        `json:"reviewed"`
	Tests            Checks     `json:"tests"`
	Security         Checks     `json:"security"`
	Verified         int        `json:"verified"`
	ReviewMinutes    Effort     `json:"review_minutes"`
	FixMinutes       Effort     `json:"fix_minutes"`
	Incidents        Proportion `json:"incidents"`
	PendingIncidents int        `json:"pending_incidents"`
}
type Checks struct {
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	Unknown int `json:"unknown"`
}

func (c *Checks) add(result string) {
	switch result {
	case "passed":
		c.Passed++
	case "failed":
		c.Failed++
	case "skipped":
		c.Skipped++
	default:
		c.Unknown++
	}
}
func (c Checks) String() string {
	return fmt.Sprintf("%d / %d / %d / %d", c.Passed, c.Failed, c.Skipped, c.Unknown)
}

type Effort struct {
	Median *float64 `json:"median"`
	N      int      `json:"n"`
}

func (e Effort) String() string {
	if e.Median == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f (%d)", *e.Median, e.N)
}
func effort(values []int) Effort {
	n := len(values)
	if n == 0 {
		return Effort{}
	}
	sort.Ints(values)
	m := float64(values[(n-1)/2]+values[n/2]) / 2
	return Effort{&m, n}
}
func (g AgentGroup) Label() string {
	mode := map[string]string{"agent": "Агент", "assisted": "С ИИ", "human": "Без ИИ", "": "Не указано"}[g.Mode]
	if g.Tool != "" {
		mode += " · " + domain.AITools[g.Tool]
	}
	risk := map[string]string{"high": "высокий", "standard": "обычный", "": "не указан"}[g.Risk]
	period := "сейчас"
	if g.Period == "previous" {
		period = "ранее"
	}
	return mode + " · " + risk + " · " + period
}
func (g AgentGroup) Pending() string {
	return fmt.Sprintf("%d из %d", g.PendingIncidents, g.Total-g.Incidents.Total)
}

// AnalyzeAgents uses release cohorts. Neither a missing declaration nor a bot name
// proves that a human or an agent wrote a change.
func AnalyzeAgents(ds *domain.Dataset, period domain.Period, filter metrics.Filter) *AgentProfile {
	type bucket struct {
		AgentGroup
		review, fix []int
	}
	profile := &AgentProfile{}
	for _, commit := range ds.Commits {
		if commit.IsMerge || !period.Contains(commit.AuthoredAt) || (filter != nil && !filter[commit.AuthorID]) {
			continue
		}
		mode := domain.GitMode(commit.Message)
		if metrics.IsBot(ds.Authors[commit.AuthorID]) && mode != "agent" && mode != "assisted" {
			continue
		}
		switch mode {
		case "human":
			profile.Git.Human++
		case "agent":
			profile.Git.Agent++
		case "assisted":
			profile.Git.Assisted++
		default:
			profile.Git.Unknown++
		}
	}
	groups := map[[4]string]*bucket{}
	previous := period.Previous()
	for _, change := range ds.Delivery.Changes {
		if (filter != nil && !filter[change.AuthorID]) || metrics.IsBot(ds.Authors[change.AuthorID]) || change.ReleasedAt.After(ds.Delivery.ObservedAt) {
			continue
		}
		window := "current"
		if !period.Contains(change.ReleasedAt) {
			if !previous.Contains(change.ReleasedAt) {
				continue
			}
			window = "previous"
		}
		ev := domain.ReleaseEvidence{}
		if change.Evidence != nil {
			ev = *change.Evidence
		}
		git := ev.Mode == "" && change.GitMode != ""
		conflict := ev.Mode != "" && change.GitMode != "" && ev.Mode != change.GitMode
		if git {
			ev.Mode = change.GitMode
		}
		if conflict {
			ev.Mode, ev.Tool = "", ""
		}
		if window == "current" {
			profile.Total++
			if ev.Mode != "" {
				profile.Labeled++
			}
			if git {
				profile.FromGit++
			}
			if conflict {
				profile.Conflicts++
			}
		}
		key := [4]string{ev.Risk, ev.Mode, ev.Tool, window}
		g := groups[key]
		if g == nil {
			g = &bucket{AgentGroup: AgentGroup{Mode: ev.Mode, Tool: ev.Tool, Risk: ev.Risk, Period: window}}
			groups[key] = g
		}
		g.Total++
		g.Tests.add(ev.Tests)
		g.Security.add(ev.Security)
		if ev.ReviewMinutes != nil {
			g.review = append(g.review, *ev.ReviewMinutes)
		}
		if ev.FixMinutes != nil {
			g.fix = append(g.fix, *ev.FixMinutes)
		}
		rid := change.PreReleaseReviewerID
		reviewer, exists := ds.Authors[rid]
		reviewed := exists && rid != 0 && change.AuthorID != 0 && rid != change.AuthorID && !metrics.IsBot(reviewer)
		if reviewed {
			g.Reviewed++
		}
		if reviewed && ev.Tests == "passed" && ev.Security == "passed" {
			g.Verified++
		}
		mature, incident := metrics.ReleaseOutcome(change, ds.Delivery.ObservedAt)
		if mature {
			g.Incidents.Total++
			if incident {
				g.Incidents.Count++
			}
		} else if incident {
			g.PendingIncidents++
		}
		if window == "current" && (ev.Mode == "agent" || ev.Mode == "assisted" || conflict) {
			var reasons []string
			if conflict {
				reasons = append(reasons, "сверить разметку Git и журнала")
			}
			if incident {
				reasons = append(reasons, "разобрать "+map[string]string{"regression": "регрессию", "rollback": "откат"}[change.IncidentKind])
			}
			if !reviewed {
				reasons = append(reasons, "проверить независимое ревью до выпуска")
			}
			for _, check := range []struct{ name, status string }{{"тесты", ev.Tests}, {"безопасность", ev.Security}} {
				if check.status != "passed" {
					reasons = append(reasons, check.name+" — "+map[string]string{"failed": "ошибка", "skipped": "пропуск", "": "нет данных"}[check.status])
				}
			}
			if len(reasons) > 0 {
				profile.Alerts = append(profile.Alerts, ReleaseAlert{change.Ref, strings.Join(reasons, ", ")})
			}
		}
	}
	if len(groups) == 0 && profile.Git == (GitModes{}) {
		return nil
	}
	for _, g := range groups {
		g.ReviewMinutes = effort(g.review)
		g.FixMinutes = effort(g.fix)
		g.Incidents = proportion(g.Incidents.Count, g.Incidents.Total)
		profile.Groups = append(profile.Groups, g.AgentGroup)
	}
	sort.Slice(profile.Groups, func(i, j int) bool {
		a, b := profile.Groups[i], profile.Groups[j]
		if a.Risk != b.Risk {
			return a.Risk < b.Risk
		}
		if a.Mode != b.Mode {
			return a.Mode < b.Mode
		}
		if a.Tool != b.Tool {
			return a.Tool < b.Tool
		}
		return a.Period < b.Period
	})
	return profile
}
