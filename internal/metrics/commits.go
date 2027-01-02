package metrics

import (
	"regexp"
	"sort"
	"strings"
	"time"

	"teampulse/internal/domain"
)

type authorAcc struct {
	commits, codeCommits, withTests, goodMsg   int
	add, del, lines, rework, offHours, weekend int
	days                                       map[string]bool
	sizes, leadTimes                           []float64
	reviews, issuesClosed                      int
}

func computeCommits(ds *domain.Dataset, p domain.Period, f Filter, opt Options, s *Snapshot, get func(int64) *authorAcc) {
	var sizes []float64
	var large, codeCommits, withTests, goodMsg, linked, offHours, weekend, lines, rework int
	personDays := map[string]bool{}
	authors := map[int64]bool{}
	lastTouch := map[string]time.Time{} // "author|path" → время последнего изменения
	type hs struct {
		changes, churn int
		authors        map[int64]bool
	}
	hot := map[string]*hs{}

	since := p.From.Add(-opt.ReworkWindow)
	for _, c := range ds.Commits { // по возрастанию времени
		if !c.AuthoredAt.Before(p.To) || !f.has(c.AuthorID) || c.AuthoredAt.Before(since) {
			continue
		}
		inScope := p.Contains(c.AuthoredAt)
		if inScope && c.IsMerge {
			s.Summary.MergeCommits++
		}
		if c.IsMerge {
			continue
		}
		var a *authorAcc
		if inScope {
			a = get(c.AuthorID)
			s.Summary.Commits++
			a.commits++
			authors[c.AuthorID] = true
			local := c.LocalTime()
			day := local.Format("2006-01-02")
			personDays[fmtID(c.AuthorID)+day] = true
			a.days[day] = true

			size := float64(c.Additions + c.Deletions)
			sizes = append(sizes, size)
			a.sizes = append(a.sizes, size)
			if int(size) > opt.LargeCommitLines {
				large++
			}
			s.Summary.Additions += c.Additions
			s.Summary.Deletions += c.Deletions
			a.add += c.Additions
			a.del += c.Deletions

			if GoodMessage(c.Message) {
				goodMsg++
				a.goodMsg++
			}
			if HasIssueRef(c.Message) {
				linked++
			}
			wd := (int(local.Weekday()) + 6) % 7 // понедельник = 0
			s.Heatmap[wd][local.Hour()]++
			switch {
			case wd >= 5:
				weekend++
				a.weekend++
			case local.Hour() < opt.WorkdayStart || local.Hour() >= opt.WorkdayEnd:
				offHours++
				a.offHours++
			}
		}

		touchesCode, touchesTests := false, false
		for _, fc := range c.Files {
			if fc.Excluded {
				continue
			}
			key := fmtID(c.AuthorID) + "|" + fc.Path
			if inScope {
				touchesCode = true
				touchesTests = touchesTests || fc.IsTest
				n := fc.Additions + fc.Deletions
				lines += n
				a.lines += n
				if last, ok := lastTouch[key]; ok && c.AuthoredAt.Sub(last) <= opt.ReworkWindow {
					rework += n
					a.rework += n
				}
				h := hot[fc.Path]
				if h == nil {
					h = &hs{authors: map[int64]bool{}}
					hot[fc.Path] = h
				}
				h.changes++
				h.churn += n
				h.authors[c.AuthorID] = true
			}
			lastTouch[key] = c.AuthoredAt
		}
		if inScope && touchesCode {
			codeCommits++
			a.codeCommits++
			if touchesTests {
				withTests++
				a.withTests++
			}
		}
	}

	sm := &s.Summary
	sm.ActiveAuthors = len(authors)
	sm.ActiveDays = len(personDays)
	sm.CommitsPerActiveDay = ratioPlain(sm.Commits, sm.ActiveDays)
	sm.MedianCommitSize = median(sizes)
	sm.LargeCommitShare = ratio(large, sm.Commits)
	sm.ReworkRate = ratio(rework, lines)
	s.EligibleCommits, s.CommitsWithTests = codeCommits, withTests
	sm.TestRatio = ratio(withTests, codeCommits)
	sm.MessageQuality = ratio(goodMsg, sm.Commits)
	sm.IssueLinkShare = ratio(linked, sm.Commits)
	sm.OffHoursShare = ratio(offHours, sm.Commits)
	sm.WeekendShare = ratio(weekend, sm.Commits)

	for path, h := range hot {
		s.Hotspots = append(s.Hotspots, Hotspot{Path: path, Changes: h.changes, Churn: h.churn, Authors: len(h.authors)})
	}
	sort.Slice(s.Hotspots, func(i, j int) bool {
		a, b := s.Hotspots[i], s.Hotspots[j]
		if a.Changes != b.Changes {
			return a.Changes > b.Changes
		}
		if a.Churn != b.Churn {
			return a.Churn > b.Churn
		}
		return a.Path < b.Path
	})
	if len(s.Hotspots) > opt.HotspotsLimit {
		s.Hotspots = s.Hotspots[:opt.HotspotsLimit]
	}
}

var (
	conventionalRe = regexp.MustCompile(`^(feat|fix|docs|style|refactor|perf|test|tests|build|ci|chore|revert)(\([^)]*\))?!?:\s*\S`)
	issueRefRe     = regexp.MustCompile(`(#\d+|\b[A-Z][A-Z0-9]+-\d+\b|![0-9]+)`)
	genericMsgs    = map[string]bool{"fix": true, "wip": true, "update": true, "updates": true, "changes": true,
		"change": true, "test": true, "tmp": true, "commit": true, "fixes": true, "minor": true, "правки": true,
		"фикс": true, "исправления": true, "изменения": true, ".": true, "-": true}
)

// GoodMessage — сообщение информативно: Conventional Commits или осмысленная тема
// длиной 10–100 символов, не из списка «пустых» (fix, wip, update…).
func GoodMessage(msg string) bool {
	subject := strings.TrimSpace(strings.SplitN(msg, "\n", 2)[0])
	if conventionalRe.MatchString(strings.ToLower(subject)) {
		return true
	}
	n := len([]rune(subject))
	if n < 10 || n > 100 {
		return false
	}
	return !genericMsgs[strings.ToLower(strings.Trim(subject, " .!"))]
}

// HasIssueRef — сообщение ссылается на задачу (#12, PROJ-34) или MR (!5).
func HasIssueRef(msg string) bool { return issueRefRe.MatchString(msg) }
