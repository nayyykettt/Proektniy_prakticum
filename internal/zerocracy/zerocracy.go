package zerocracy

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
)

// Виды событий в журнале вклада.
const (
	KindMRMerged   = "mr_merged"
	KindMRSmall    = "mr_small"
	KindMRLarge    = "mr_large"
	KindMRNoReview = "mr_no_review"
	KindReview     = "review"
	KindIssue      = "issue_closed"
	KindCommit     = "commit_linked"
	KindOverdue    = "overdue"
	KindBoardTask  = "board_task_closed"
	KindAccepted   = "accepted_result"
	KindLegacy     = "legacy_award"
	KindCorrection = "result_correction"
)

// KindTitles — подписи событий для UI и отчётов.
var KindTitles = map[string]string{
	KindMRMerged: "Влитые MR", KindMRSmall: "Компактные MR", KindMRLarge: "Огромные MR",
	KindMRNoReview: "MR без ревью", KindReview: "Ревью", KindIssue: "Закрытые задачи",
	KindCommit: "Коммиты со ссылкой на задачу", KindOverdue: "Просроченные задачи",
	KindBoardTask: "Закрытые задания на доске",
	KindAccepted:  "Принятые результаты", KindLegacy: "Исторические начисления", KindCorrection: "Поправки",
}

// Event — запись журнала: кто, когда, за что и сколько баллов.
type Event struct {
	AuthorID      int64     `json:"author_id"`
	At            time.Time `json:"at"`
	Kind          string    `json:"kind"`
	Points        int       `json:"points"`
	Ref           string    `json:"ref"`
	Reason        string    `json:"reason"`
	EventKey      string    `json:"event_key,omitempty"`
	ResultKey     string    `json:"result_key,omitempty"`
	Role          string    `json:"role,omitempty"`
	AuthorName    string    `json:"author_name,omitempty"`
	Evidence      string    `json:"evidence,omitempty"`
	PolicyVersion int64     `json:"policy_version,omitempty"`
	Budget        int       `json:"budget,omitempty"`
	AcceptedBy    int64     `json:"accepted_by,omitempty"`
	CorrectionOf  string    `json:"correction_of,omitempty"`
	Legacy        bool      `json:"legacy,omitempty"`
}

// BoardCardID is the validated numeric ID for a canonical internal link.
func (e Event) BoardCardID() int64 {
	key := e.EventKey
	if e.CorrectionOf != "" {
		key = e.CorrectionOf
	}
	if !strings.HasPrefix(key, "card:") {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(key, "card:"), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// Score — итог разработчика.
type Score struct {
	AuthorID       int64          `json:"author_id"`
	Name           string         `json:"name"`
	Points         int            `json:"points"`
	AcceptedPoints int            `json:"accepted_points"`
	LegacyPoints   int            `json:"legacy_points"`
	Breakdown      map[string]int `json:"breakdown"`
	Share          float64        `json:"share"` // доля в положительных баллах команды, %
}

// PendingActivity is visible evidence, not a personal score or acceptance.
type PendingActivity struct {
	AuthorID int64  `json:"author_id"`
	Ref      string `json:"ref"`
	Title    string `json:"title"`
}

// OverdueState is a point-in-time status; it is intentionally non-additive.
type OverdueState struct {
	AuthorID int64  `json:"author_id"`
	Ref      string `json:"ref"`
	Days     int    `json:"days"`
}

// Contribution uses accepted-result events; old archives have an empty Mode.
type Contribution struct {
	Scores        []Score           `json:"scores"`
	Events        []Event           `json:"events"`
	Total         int               `json:"total"`
	Policy        Policy            `json:"policy"`
	Mode          string            `json:"mode,omitempty"`
	AcceptedTotal int               `json:"accepted_total"`
	LegacyTotal   int               `json:"legacy_total"`
	Provisional   []PendingActivity `json:"provisional,omitempty"`
	Overdue       []OverdueState    `json:"overdue,omitempty"`
}

// Evaluate credits each accepted canonical work item once. Activity is not
// currency: raw commits, MR size/count, comments and external issue closure
// cannot mint personal points. The ledger contains the captured weights.
func Evaluate(ds *domain.Dataset, p domain.Period, f metrics.Filter, pol Policy) Contribution {
	res := Contribution{Policy: pol, Mode: "verified_results"}
	in := func(id int64) bool { return (f == nil || f[id]) }
	seen := map[string]bool{}
	roots := map[string]bool{}
	claimedPR := map[int]bool{}
	for _, e := range ds.ScoreResultEvents {
		if !e.At.Before(p.To) || seen[e.EventKey] {
			continue
		}
		seen[e.EventKey] = true
		if e.CorrectionOf == "" {
			roots[e.ResultKey] = true
			for _, id := range e.PRIDs {
				claimedPR[id] = true
			}
		}
		attributed := e.AttributedAt
		if attributed.IsZero() {
			attributed = e.At
		}
		if !p.Contains(e.At) || !in(e.AuthorID) || !ds.MemberAt(e.AuthorID, attributed) {
			continue
		}
		kind := KindAccepted
		if e.Legacy {
			kind = KindLegacy
		}
		if e.CorrectionOf != "" {
			kind = KindCorrection
		}
		res.Events = append(res.Events, Event{AuthorID: e.AuthorID, At: e.At, Kind: kind, Points: e.Points, Ref: e.ResultKey, Reason: e.Title,
			EventKey: e.EventKey, ResultKey: e.ResultKey, AuthorName: e.AuthorName, Role: e.Role, Evidence: e.Evidence, PolicyVersion: e.PolicyVersion,
			Budget: e.Budget, AcceptedBy: e.AcceptedBy, CorrectionOf: e.CorrectionOf, Legacy: e.Legacy})
		if e.Legacy {
			res.LegacyTotal += e.Points
		} else {
			res.AcceptedTotal += e.Points
		}
	}
	// Compatibility for pre-ledger fixture/import data. Normal persisted
	// board awards are already represented in the ledger (including migration).
	for _, award := range ds.BoardAwards {
		if ds.ScoreLedgerLoaded {
			break
		}
		key := fmt.Sprintf("card:%d", award.CardID)
		if seen[key] || !p.Contains(award.ClosedAt) || !in(award.AuthorID) || award.AuthorID == 0 {
			continue
		}
		seen[key] = true
		res.Events = append(res.Events, Event{AuthorID: award.AuthorID, At: award.ClosedAt, Kind: KindLegacy, Points: award.Points,
			Ref: fmt.Sprintf("Доска #%d", award.CardID), Reason: award.Title, AuthorName: ds.Authors[award.AuthorID].Name, Legacy: true})
		res.LegacyTotal += award.Points
	}
	for _, mr := range ds.MergeRequests {
		if mr.MergedAt != nil && p.Contains(*mr.MergedAt) && in(mr.AuthorID) && ds.MemberAt(mr.AuthorID, *mr.MergedAt) && !claimedPR[mr.IID] {
			res.Provisional = append(res.Provisional, PendingActivity{mr.AuthorID, fmt.Sprintf("!%d", mr.IID), mr.Title})
		}
	}
	for _, is := range ds.Issues {
		key := fmt.Sprintf("issue:%d", is.IID)
		if is.ClosedAt != nil && p.Contains(*is.ClosedAt) && in(is.AssigneeID) && ds.MemberAt(is.AssigneeID, *is.ClosedAt) && !roots[key] {
			res.Provisional = append(res.Provisional, PendingActivity{is.AssigneeID, key, is.Title})
		}
		age := p.To.Sub(is.CreatedAt)
		if is.AssigneeID != 0 && in(is.AssigneeID) && ds.MemberAt(is.AssigneeID, p.To.Add(-time.Second)) &&
			(is.ClosedAt == nil || !is.ClosedAt.Before(p.To)) && is.CreatedAt.Before(p.To) && age > time.Duration(pol.OverdueDays)*24*time.Hour {
			res.Overdue = append(res.Overdue, OverdueState{is.AssigneeID, key, int(age.Hours() / 24)})
		}
	}
	sort.Slice(res.Events, func(i, j int) bool {
		a, b := res.Events[i], res.Events[j]
		if !a.At.Equal(b.At) {
			return a.At.After(b.At)
		}
		if a.Ref != b.Ref {
			return a.Ref < b.Ref
		}
		return a.EventKey < b.EventKey
	})
	byAuthor := map[int64]*Score{}
	positive := 0
	for _, e := range res.Events {
		res.Total += e.Points
		if e.AuthorID == 0 {
			continue
		}
		s := byAuthor[e.AuthorID]
		if s == nil {
			name := e.AuthorName
			if name == "" {
				name = ds.Authors[e.AuthorID].Name
			}
			s = &Score{AuthorID: e.AuthorID, Name: name, Breakdown: map[string]int{}}
			byAuthor[e.AuthorID] = s
		}
		s.Points += e.Points
		if e.Legacy {
			s.LegacyPoints += e.Points
		} else {
			s.AcceptedPoints += e.Points
		}
		s.Breakdown[e.Kind] += e.Points
	}
	for _, s := range byAuthor {
		positive += max(s.AcceptedPoints, 0)
	}
	for _, s := range byAuthor {
		if positive > 0 {
			s.Share = math.Round(float64(max(s.AcceptedPoints, 0))/float64(positive)*1000) / 10
		}
		res.Scores = append(res.Scores, *s)
	}
	sort.Slice(res.Scores, func(i, j int) bool {
		a, b := res.Scores[i], res.Scores[j]
		if a.AcceptedPoints != b.AcceptedPoints {
			return a.AcceptedPoints > b.AcceptedPoints
		}
		if a.Name == b.Name {
			return a.AuthorID < b.AuthorID
		}
		return a.Name < b.Name
	})
	return res
}

// IssuePoints suggests a planned budget. A known zero-valued label really
// means zero, rather than silently falling back to the default weight.
func IssuePoints(is domain.Issue, pol Policy) (int, string) {
	best, label, found := 0, "", false
	for _, l := range is.Labels {
		if v, ok := pol.LabelPoints[strings.ToLower(l)]; ok && (!found || v > best) {
			best, label, found = v, l, true
		}
	}
	if !found {
		return pol.IssueClosed, ""
	}
	return best, " [" + label + "]"
}

// Candidate — кандидат на задачу.
type Candidate struct {
	AuthorID  int64   `json:"author_id"`
	Name      string  `json:"name"`
	Login     string  `json:"login,omitempty"`
	Score     float64 `json:"score"`
	Expertise float64 `json:"expertise"` // 0..1 относительно лучшего кандидата
	Load      int     `json:"load"`      // открытых назначенных задач
	Reason    string  `json:"reason"`
}

// Suggestion — рекомендация исполнителя для неназначенной задачи.
type Suggestion struct {
	IssueIID   int         `json:"issue_iid"`
	Title      string      `json:"title"`
	Labels     []string    `json:"labels"`
	Candidates []Candidate `json:"candidates"`
}

// Веса скоринга: экспертиза важнее, но перегруженного человека система обходит.
const (
	expertiseWeight = 0.6
	loadWeight      = 0.4
	ActiveWindow    = 90 * 24 * time.Hour
)

// Suggest подбирает исполнителей для открытых неназначенных задач:
// экспертиза (пути файлов и метки прошлых задач, пересекающиеся с задачей) и текущая загрузка.
func Suggest(ds *domain.Dataset, now time.Time, f metrics.Filter, limit int) []Suggestion {
	affinity := map[int64]map[string]float64{}
	add := func(aid int64, token string, w float64) {
		if affinity[aid] == nil {
			affinity[aid] = map[string]float64{}
		}
		affinity[aid][token] += w
	}
	for _, c := range ds.Commits {
		if c.IsMerge || now.Sub(c.AuthoredAt) > ActiveWindow || (f != nil && !f[c.AuthorID]) {
			continue
		}
		for _, fc := range c.Files {
			if fc.Excluded {
				continue
			}
			w := math.Log1p(float64(fc.Additions + fc.Deletions))
			for _, t := range tokens(fc.Path) {
				add(c.AuthorID, t, w)
			}
		}
	}
	load := map[int64]int{}
	for _, is := range ds.Issues {
		if is.AssigneeID == 0 {
			continue
		}
		if is.ClosedAt == nil {
			load[is.AssigneeID]++
		} else if _, ok := affinity[is.AssigneeID]; ok {
			for _, l := range is.Labels {
				add(is.AssigneeID, strings.ToLower(l), 3)
			}
			for _, t := range tokens(is.Title) {
				add(is.AssigneeID, t, 1)
			}
		}
	}
	if len(affinity) == 0 {
		return nil
	}
	maxLoad := 0
	for aid := range affinity {
		maxLoad = max(maxLoad, load[aid])
	}

	var out []Suggestion
	for _, is := range ds.Issues {
		if is.ClosedAt != nil || is.AssigneeID != 0 {
			continue
		}
		want := tokens(is.Title)
		for _, l := range is.Labels {
			want = append(want, strings.ToLower(l))
		}
		raw := map[int64]float64{}
		matched := map[int64][]string{}
		best := 0.0
		for aid, aff := range affinity {
			for _, t := range want {
				if v := aff[t]; v > 0 {
					raw[aid] += v
					matched[aid] = append(matched[aid], t)
				}
			}
			best = max(best, raw[aid])
		}
		var cands []Candidate
		for aid := range affinity {
			exp := 0.0
			if best > 0 {
				exp = raw[aid] / best
			}
			loadScore := 1 - float64(load[aid])/float64(maxLoad+1)
			a := ds.Authors[aid]
			reason := fmt.Sprintf("загрузка: %d открытых задач", load[aid])
			if len(matched[aid]) > 0 {
				reason = "опыт: " + strings.Join(uniq(matched[aid], 4), ", ") + "; " + reason
			}
			cands = append(cands, Candidate{
				AuthorID: aid, Name: a.Name, Login: a.Login, Load: load[aid], Reason: reason,
				Expertise: math.Round(exp*100) / 100,
				Score:     math.Round((expertiseWeight*exp+loadWeight*loadScore)*100) / 100,
			})
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].Score != cands[j].Score {
				return cands[i].Score > cands[j].Score
			}
			return cands[i].AuthorID < cands[j].AuthorID
		})
		if len(cands) > 3 {
			cands = cands[:3]
		}
		out = append(out, Suggestion{IssueIID: is.IID, Title: is.Title, Labels: is.Labels, Candidates: cands})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

var stopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true, "into": true, "add": true, "fix": true,
	"src": true, "internal": true, "pkg": true, "lib": true, "app": true, "main": true, "index": true, "test": true,
	"tests": true, "для": true, "при": true, "как": true, "что": true, "добавить": true, "исправить": true, "ошибка": true,
	"go": true, "js": true, "ts": true, "py": true, "java": true, "md": true, "json": true, "yaml": true, "yml": true,
}

// tokens разбивает путь или заголовок на значимые слова (≥ 3 символов, без стоп-слов).
func tokens(s string) []string {
	parts := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	var out []string
	for _, p := range parts {
		if len([]rune(p)) >= 3 && !stopWords[p] {
			out = append(out, p)
		}
	}
	return out
}

func uniq(s []string, limit int) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}
