package metrics

import (
	"time"

	"teampulse/internal/domain"
)

// A close exactly on the exclusive upper boundary belongs to the next period.
func openAtEnd(end, created time.Time, state string, closed, merged *time.Time) bool {
	if !created.Before(end) {
		return false
	}
	if merged != nil {
		return !merged.Before(end)
	}
	if closed != nil {
		return !closed.Before(end)
	}
	return state == "opened" || state == "open"
}

func computeProvider(ds *domain.Dataset, p domain.Period, f Filter, opt Options, s *Snapshot, get func(int64) *authorAcc) {
	var lead, firstReview, mrSizes []float64
	var large, coverageUnknown int
	end := p.To.Add(-time.Nanosecond)
	var totalHours float64
	sm := &s.Summary
	for _, mr := range ds.MergeRequests {
		if ds.MemberAt(mr.AuthorID, end) && f.has(mr.AuthorID) && openAtEnd(p.To, mr.CreatedAt, mr.State, mr.ClosedAt, mr.MergedAt) {
			sm.OpenPR++
		}
		decisions := mr.ReviewDecisions(p.To)
		if p.Contains(mr.CreatedAt) && f.has(mr.AuthorID) && ds.MemberAt(mr.AuthorID, mr.CreatedAt) {
			sm.MROpened++
			for _, r := range decisions {
				if r.Kind == "approved" || r.Kind == "changes" {
					firstReview = append(firstReview, hours(r.At.Sub(mr.CreatedAt)))
					break
				}
			}
		}
		type reviewKey struct {
			author   int64
			revision string
		}
		seen := map[reviewKey]bool{}
		for _, r := range decisions {
			if r.Kind == "dismissed" {
				continue
			}
			k := reviewKey{r.AuthorID, r.Revision}
			if seen[k] {
				continue
			}
			seen[k] = true
			if p.Contains(r.At) && f.has(r.AuthorID) && ds.MemberAt(r.AuthorID, r.At) {
				sm.ReviewsGiven++
				get(r.AuthorID).reviews++
			}
		}
		if mr.MergedAt == nil || !p.Contains(*mr.MergedAt) || !f.has(mr.AuthorID) || !ds.MemberAt(mr.AuthorID, *mr.MergedAt) {
			continue
		}
		sm.MRMerged++
		lt := hours(mr.MergedAt.Sub(mr.CreatedAt))
		totalHours += lt
		lead = append(lead, lt)
		a := get(mr.AuthorID)
		a.leadTimes = append(a.leadTimes, lt)
		known, reviewed, _ := mr.ReviewStatus(p.To)
		if !known {
			coverageUnknown++
		} else {
			if reviewed {
				s.ReviewedMR++
			} else if mr.IID > 0 && len(s.UnreviewedExamples) < 3 {
				s.UnreviewedExamples = append(s.UnreviewedExamples, mr.IID)
			}
		}
		if mr.Additions >= 0 {
			size := mr.Additions + mr.Deletions
			mrSizes = append(mrSizes, float64(size))
			if size > opt.LargeMRLines {
				large++
			}
		}
	}
	if len(lead) > 0 {
		avg := totalHours / float64(len(lead))
		sm.MRLeadTimeMeanH = &avg
	}
	sm.MRLeadTimeMedianH, sm.MRLeadTimeP85H = medianAndP85(lead)
	sm.FirstReviewMedianH = median(firstReview)
	sm.MedianMRSize = median(mrSizes)
	sm.LargeMRShare = ratio(large, len(mrSizes))
	s.ReviewUnknownMR = coverageUnknown
	if coverageUnknown == 0 {
		sm.ReviewCoverage = ratio(s.ReviewedMR, sm.MRMerged)
	}

	var cycle []float64
	for _, is := range ds.Issues {
		if !f.has(is.AssigneeID) {
			continue
		}
		if ds.MemberAt(is.AssigneeID, end) && openAtEnd(p.To, is.CreatedAt, is.State, is.ClosedAt, nil) {
			sm.OpenIssues++
		}
		if p.Contains(is.CreatedAt) && ds.MemberAt(is.AssigneeID, is.CreatedAt) {
			sm.IssuesOpened++
		}
		if is.ClosedAt == nil || !p.Contains(*is.ClosedAt) || !ds.MemberAt(is.AssigneeID, *is.ClosedAt) {
			continue
		}
		sm.IssuesClosed++
		cycle = append(cycle, hours(is.ClosedAt.Sub(is.CreatedAt)))
		if is.AssigneeID != 0 {
			get(is.AssigneeID).issuesClosed++
		}
	}
	sm.IssueCycleMedianH = median(cycle)
}
