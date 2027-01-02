package metrics

import (
	"time"

	"teampulse/internal/domain"
)

func weekly(ds *domain.Dataset, p domain.Period, f Filter) []WeekPoint {
	start := WeekStart(p.From)
	var points []WeekPoint
	index := map[time.Time]int{}
	for w := start; w.Before(p.To); w = w.AddDate(0, 0, 7) {
		index[w] = len(points)
		points = append(points, WeekPoint{WeekStart: w})
	}
	authors := make([]map[int64]bool, len(points))
	leads := make([][]float64, len(points))
	at := func(t time.Time) int {
		if !p.Contains(t) {
			return -1
		}
		if i, ok := index[WeekStart(t)]; ok {
			return i
		}
		return -1
	}
	for _, c := range ds.Commits {
		i := at(c.AuthoredAt)
		if i < 0 || c.IsMerge || !f.has(c.AuthorID) {
			continue
		}
		points[i].Commits++
		points[i].Additions += c.Additions
		points[i].Deletions += c.Deletions
		if authors[i] == nil {
			authors[i] = map[int64]bool{}
		}
		authors[i][c.AuthorID] = true
	}
	for _, mr := range ds.MergeRequests {
		if mr.MergedAt == nil || !f.has(mr.AuthorID) || !ds.MemberAt(mr.AuthorID, *mr.MergedAt) {
			continue
		}
		if i := at(*mr.MergedAt); i >= 0 {
			points[i].MRMerged++
			leads[i] = append(leads[i], hours(mr.MergedAt.Sub(mr.CreatedAt)))
		}
	}
	for _, is := range ds.Issues {
		if is.ClosedAt == nil || !f.has(is.AssigneeID) || !ds.MemberAt(is.AssigneeID, *is.ClosedAt) {
			continue
		}
		if i := at(*is.ClosedAt); i >= 0 {
			points[i].IssuesClosed++
		}
	}
	for i := range points {
		points[i].ActiveAuthors = len(authors[i])
		points[i].MRLeadMedianH = median(leads[i])
	}
	return points
}

// WeekStart возвращает понедельник 00:00 UTC недели, содержащей t.
func WeekStart(t time.Time) time.Time {
	t = t.UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}
