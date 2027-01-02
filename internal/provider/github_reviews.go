package provider

import (
	"fmt"
	"slices"
	"strings"
	"teampulse/internal/domain"
)

// NormalizeGitHubPull converts the same timeline used by the graph into
// provider decision evidence. A partial timeline cannot certify any review.
func NormalizeGitHubPull(p *domain.Pull, meta domain.PullCache) domain.MergeRequest {
	mr := p.MergeRequest
	mr.Reviews = nil
	mr.FirstReviewAt = nil
	mr.ReviewsComplete = p.EventsOK
	mr.HeadRevision = p.HeadSHA
	mr.ProviderBot = mr.ProviderBot || meta.Blocked[mr.AuthorLogin]
	if p.FilesOK {
		mr.Additions, mr.Deletions = 0, 0
		for _, f := range p.Changes {
			mr.Additions += f.Additions
			mr.Deletions += f.Deletions
		}
	} else {
		mr.Additions, mr.Deletions = -1, -1
	}
	if !mr.ReviewsComplete || mr.ProviderBot {
		return mr
	}
	events := slices.Clone(p.Events)
	slices.SortStableFunc(events, func(a, b domain.ReviewEvent) int { return a.At.Compare(b.At) })
	prior := map[int64]domain.Review{}
	previousKinds := map[int64]string{}
	for _, e := range events {
		if e.Kind == "dismissed" && !e.Submitted && (e.PreviousResult == "approved" || e.PreviousResult == "changes") && e.ReviewID > 0 {
			previousKinds[e.ReviewID] = e.PreviousResult
		}
	}
	for _, e := range events {
		if e.At.Before(mr.CreatedAt) || e.At.IsZero() {
			continue
		}
		if e.Kind == "dismissed" && !e.Submitted {
			if r, ok := prior[e.ReviewID]; ok {
				r.EventKey = e.EventKey
				if r.EventKey == "" {
					r.EventKey = fmt.Sprintf("github:dismissed:%d:%d", e.ReviewID, e.At.UnixNano())
				}
				r.Kind = "dismissed"
				r.At = e.At
				mr.Reviews = append(mr.Reviews, r)
			}
			continue
		}
		if e.Kind == "dismissed" && e.Submitted {
			// A withdrawn submission can be classified historically only when
			// the provider separately supplied its previous decision type.
			e.Kind = previousKinds[e.ReviewID]
			if e.Kind == "" {
				mr.ReviewsComplete = false
				continue
			}
		}
		if (e.Kind == "approved" || e.Kind == "changes") && e.Submitted && e.ReviewID <= 0 {
			mr.ReviewsComplete = false
		}
		if (e.Kind != "approved" && e.Kind != "changes") || !e.Submitted || e.ReviewID <= 0 ||
			!human(e.Actor, mr.AuthorLogin) || meta.Blocked[strings.ToLower(e.Actor)] || (mr.ProviderAuthorID != 0 && e.ActorID == mr.ProviderAuthorID) {
			continue
		}
		key := e.EventKey
		if key == "" {
			key = fmt.Sprintf("github:reviewed:%d", e.ReviewID)
		}
		r := domain.Review{EventKey: key, Kind: e.Kind, Revision: e.Commit, AuthorLogin: strings.ToLower(e.Actor), AuthorName: e.Actor, ProviderActorID: e.ActorID, At: e.At}
		if e.Path != "" {
			r.Paths = []string{e.Path}
		}
		prior[e.ReviewID] = r
		mr.Reviews = append(mr.Reviews, r)
		if mr.FirstReviewAt == nil || e.At.Before(*mr.FirstReviewAt) {
			at := e.At
			mr.FirstReviewAt = &at
		}
	}
	return mr
}
