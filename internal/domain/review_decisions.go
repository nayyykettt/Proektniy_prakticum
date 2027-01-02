package domain

import (
	"sort"
	"strings"
	"time"
)

// ReviewDecisions returns independently checkable provider events in time order.
// Old aggregate rows are not proof of any review decision.
func (m MergeRequest) ReviewDecisions(until time.Time) []Review {
	if !m.ReviewsComplete || m.ProviderBot {
		return nil
	}
	out := []Review{}
	seen := map[string]bool{}
	for _, r := range m.Reviews {
		if r.EventKey == "" || seen[r.EventKey] || r.AuthorID == 0 || r.AuthorID == m.AuthorID || (m.ProviderAuthorID != 0 && r.ProviderActorID == m.ProviderAuthorID) || r.At.Before(m.CreatedAt) || !r.At.Before(until) ||
			(m.MergedAt != nil && !r.At.Before(*m.MergedAt)) || (r.Kind != "approved" && r.Kind != "changes" && r.Kind != "dismissed") {
			continue
		}
		seen[r.EventKey] = true
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// ReviewStatus distinguishes a missing current-version proof from a
// confirmed lack of review. Symbolic T1 timeline markers support episode
// counting, not a claim that the reviewer approved a particular commit SHA.
func (m MergeRequest) ReviewStatus(until time.Time) (known, reviewed, approved bool) {
	if !m.ReviewsComplete || m.HeadRevision == "" || strings.HasPrefix(m.HeadRevision, "t1:") || m.ProviderBot {
		return false, false, false
	}
	active := map[int64]string{}
	uncertain := false
	for _, r := range m.ReviewDecisions(until) {
		if r.Revision == "" || strings.HasPrefix(r.Revision, "t1:") {
			uncertain = true
			if r.Kind == "dismissed" || r.Kind == "changes" {
				delete(active, r.AuthorID)
			}
			continue
		}
		if r.Revision != m.HeadRevision {
			continue
		}
		if r.Kind == "dismissed" {
			delete(active, r.AuthorID)
		} else {
			active[r.AuthorID] = r.Kind
		}
	}
	for _, kind := range active {
		reviewed = true
		approved = approved || kind == "approved"
	}
	return reviewed || !uncertain, reviewed, approved
}

// IndependentApproval requires a known current revision, not a generic
// comment, a withdrawn review, or approval of a previous version.
func (m MergeRequest) IndependentApproval(until time.Time) bool {
	if m.MergedAt == nil || m.MergedAt.After(until) {
		return false
	}
	_, _, approved := m.ReviewStatus(until)
	return approved
}
