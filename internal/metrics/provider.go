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
	var large int
	var totalHours float64
	sm := &s.Summary
	for _, mr := range ds.MergeRequests {
		if f.has(mr.AuthorID) && openAtEnd(p.To, mr.CreatedAt, mr.State, mr.ClosedAt, mr.MergedAt) {
			sm.OpenPR++
		}
		if p.Contains(mr.CreatedAt) && f.has(mr.AuthorID) {
			sm.MROpened++
			if fr := firstReviewAt(mr); fr != nil {
				firstReview = append(firstReview, hours(fr.Sub(mr.CreatedAt)))
			}
		}
		for _, r := range mr.Reviews {
			if p.Contains(r.At) && f.has(r.AuthorID) {
				sm.ReviewsGiven++
				get(r.AuthorID).reviews++
			}
		}
		if mr.MergedAt == nil || !p.Contains(*mr.MergedAt) || !f.has(mr.AuthorID) {
			continue
		}
		sm.MRMerged++
		lt := hours(mr.MergedAt.Sub(mr.CreatedAt))
		totalHours += lt
		lead = append(lead, lt)
		a := get(mr.AuthorID)
		a.leadTimes = append(a.leadTimes, lt)
		if len(mr.Reviews) > 0 {
			s.ReviewedMR++
		} else if mr.IID > 0 && len(s.UnreviewedExamples) < 3 {
			s.UnreviewedExamples = append(s.UnreviewedExamples, mr.IID)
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
	sm.ReviewCoverage = ratio(s.ReviewedMR, sm.MRMerged)

	var cycle []float64
	for _, is := range ds.Issues {
		if !f.has(is.AssigneeID) {
			continue
		}
		if openAtEnd(p.To, is.CreatedAt, is.State, is.ClosedAt, nil) {
			sm.OpenIssues++
		}
		if p.Contains(is.CreatedAt) {
			sm.IssuesOpened++
		}
		if is.ClosedAt == nil || !p.Contains(*is.ClosedAt) {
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

func firstReviewAt(mr domain.MergeRequest) *time.Time {
	if mr.FirstReviewAt != nil {
		return mr.FirstReviewAt
	}
	if len(mr.Reviews) > 0 {
		t := mr.Reviews[0].At
		return &t
	}
	return nil
}
