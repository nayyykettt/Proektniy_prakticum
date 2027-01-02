// Package metrics рассчитывает метрики производительности команды за период.
// Все функции чистые: на вход — данные, на выход — снимок метрик.
package metrics

import (
	"sort"
	"time"

	"teampulse/internal/domain"
)

// Options — пороги и настройки расчёта.
type Options struct {
	WorkdayStart     int           // начало рабочего дня, час
	WorkdayEnd       int           // конец рабочего дня, час
	LargeCommitLines int           // «большой» коммит, строк
	LargeMRLines     int           // «большой» MR, строк
	ReworkWindow     time.Duration // окно доработки недавнего кода
	OwnershipWindow  time.Duration // какие файлы считаются «живыми» для bus factor
	HotspotsLimit    int
}

// DefaultOptions — значения по умолчанию (обоснование в docs/metrics.md).
func DefaultOptions() Options {
	return Options{
		WorkdayStart:     9,
		WorkdayEnd:       19,
		LargeCommitLines: 500,
		LargeMRLines:     400,
		ReworkWindow:     21 * 24 * time.Hour,
		OwnershipWindow:  365 * 24 * time.Hour,
		HotspotsLimit:    10,
	}
}

// Summary — агрегированные метрики. nil означает «нет данных для расчёта».
type Summary struct {
	DeliverySummary
	Commits             int      `json:"commits"`
	MergeCommits        int      `json:"merge_commits"`
	ActiveAuthors       int      `json:"active_authors"`
	ActiveDays          int      `json:"active_days"` // человеко-дни с коммитами
	CommitsPerActiveDay *float64 `json:"commits_per_active_day"`
	Additions           int      `json:"additions"`
	Deletions           int      `json:"deletions"`
	MedianCommitSize    *float64 `json:"median_commit_size"`
	LargeCommitShare    *float64 `json:"large_commit_share"`
	ReworkRate          *float64 `json:"rework_rate"`
	TestRatio           *float64 `json:"test_ratio"`
	MessageQuality      *float64 `json:"message_quality"`
	IssueLinkShare      *float64 `json:"issue_link_share"`
	OffHoursShare       *float64 `json:"off_hours_share"`
	WeekendShare        *float64 `json:"weekend_share"`
	BusFactor           int      `json:"bus_factor"`
	FilesTracked        int      `json:"files_tracked"`

	MROpened           int      `json:"mr_opened"`
	MRMerged           int      `json:"mr_merged"`
	OpenIssues         int      `json:"open_issues"`
	OpenPR             int      `json:"open_pr"`
	MRLeadTimeMeanH    *float64 `json:"mr_lead_time_mean_h"`
	MRLeadTimeMedianH  *float64 `json:"mr_lead_time_median_h"`
	MRLeadTimeP85H     *float64 `json:"mr_lead_time_p85_h"`
	FirstReviewMedianH *float64 `json:"first_review_median_h"`
	MedianMRSize       *float64 `json:"median_mr_size"`
	LargeMRShare       *float64 `json:"large_mr_share"`
	ReviewCoverage     *float64 `json:"review_coverage"`
	ReviewsGiven       int      `json:"reviews_given"`
	IssuesOpened       int      `json:"issues_opened"`
	IssuesClosed       int      `json:"issues_closed"`
	IssueCycleMedianH  *float64 `json:"issue_cycle_median_h"`
}

// AuthorStats — вклад одного разработчика.
type AuthorStats struct {
	Verified          bool     `json:"verified"`
	AuthorID          int64    `json:"author_id"`
	Name              string   `json:"name"`
	Email             string   `json:"email,omitempty"`
	Commits           int      `json:"commits"`
	ActiveDays        int      `json:"active_days"`
	Additions         int      `json:"additions"`
	Deletions         int      `json:"deletions"`
	MedianCommitSize  *float64 `json:"median_commit_size"`
	TestRatio         *float64 `json:"test_ratio"`
	MessageQuality    *float64 `json:"message_quality"`
	ReworkRate        *float64 `json:"rework_rate"`
	OffHoursShare     *float64 `json:"off_hours_share"`
	MRMerged          int      `json:"mr_merged"`
	MRLeadTimeMedianH *float64 `json:"mr_lead_time_median_h"`
	ReviewsGiven      int      `json:"reviews_given"`
	IssuesClosed      int      `json:"issues_closed"`
	FilesOwned        int      `json:"files_owned"`
}

// WeekPoint — значения за неделю (понедельник, UTC).
type WeekPoint struct {
	AcceptedTasks *float64  `json:"accepted_tasks"`
	WeekStart     time.Time `json:"week_start"`
	Commits       int       `json:"commits"`
	Additions     int       `json:"additions"`
	Deletions     int       `json:"deletions"`
	ActiveAuthors int       `json:"active_authors"`
	MRMerged      int       `json:"mr_merged"`
	MRLeadMedianH *float64  `json:"mr_lead_median_h"`
	IssuesClosed  int       `json:"issues_closed"`
}

// Hotspot — часто изменяемый файл (кандидат на рефакторинг).
type Hotspot struct {
	Path    string `json:"path"`
	Changes int    `json:"changes"`
	Churn   int    `json:"churn"`
	Authors int    `json:"authors"`
}

// OwnerShare — доля файлов, которыми «владеет» автор.
type OwnerShare struct {
	AuthorID int64   `json:"author_id"`
	Name     string  `json:"name"`
	Files    int     `json:"files"`
	Share    float64 `json:"share"`
}

// Snapshot — полный набор метрик за период.
type Snapshot struct {
	ReviewUnknownMR    int                  `json:"review_unknown_mr"`
	Integrity          IntegrityReport      `json:"integrity"`
	Knowledge          KnowledgeCoverage    `json:"knowledge"`
	TestEvidence       TestEvidenceCoverage `json:"test_evidence"`
	EligibleCommits    int                  `json:"eligible_commits"`
	CommitsWithTests   int                  `json:"commits_with_tests"`
	ReviewedMR         int                  `json:"reviewed_mr"`
	UnreviewedExamples []int                `json:"unreviewed_examples,omitempty"`
	Delivery           DeliveryCoverage     `json:"delivery"`
	Period             domain.Period        `json:"period"`
	Summary            Summary              `json:"summary"`
	Authors            []AuthorStats        `json:"authors"`
	Weekly             []WeekPoint          `json:"weekly"`
	Heatmap            [7][24]int           `json:"heatmap"` // [понедельник..воскресенье][час]
	Hotspots           []Hotspot            `json:"hotspots"`
	Ownership          []OwnerShare         `json:"ownership"`
	HasProviderData    bool                 `json:"has_provider_data"`
}

// HasActivity учитывает работу с задачами и поставками даже без новых коммитов.
func (s Snapshot) HasActivity() bool {
	sm, d := s.Summary, s.Delivery
	return sm.Commits > 0 || sm.MRMerged > 0 || sm.MROpened > 0 || sm.ReviewsGiven > 0 ||
		sm.IssuesOpened > 0 || sm.IssuesClosed > 0 || len(s.Authors) > 0 ||
		d.AcceptedCount > 0 || d.ReviewsReady > 0 || d.MatureChanges > 0 || d.PendingChanges > 0
}

// Filter ограничивает расчёт набором авторов (команда). nil — все авторы.
type Filter map[int64]bool

func (f Filter) has(id int64) bool { return f == nil || f[id] }

// Compute рассчитывает снимок метрик за период.
func Compute(ds *domain.Dataset, p domain.Period, f Filter, opt Options) Snapshot {
	s := Snapshot{Period: p, HasProviderData: len(ds.MergeRequests)+len(ds.Issues) > 0}
	s.Integrity = inspectActivity(ds, p, f)
	ds = deduplicateGit(ds)
	acc := map[int64]*authorAcc{}
	get := func(id int64) *authorAcc {
		if a, ok := acc[id]; ok {
			return a
		}
		a := &authorAcc{days: map[string]bool{}}
		acc[id] = a
		return a
	}

	computeCommits(ds, p, f, opt, &s, get)
	computeProvider(ds, p, f, opt, &s, get)
	owned := computeOwnership(ds, p, f, opt, &s)
	s.Weekly = weekly(ds, p, f)
	computeDelivery(ds, p, f, &s, get)
	for _, award := range ds.BoardAwards {
		if _, ok := ds.Authors[award.AuthorID]; ok && p.Contains(award.ClosedAt) && f.has(award.AuthorID) {
			get(award.AuthorID)
		}
	}

	for id, a := range acc {
		au := ds.Authors[id]
		st := AuthorStats{
			AuthorID: id, Name: au.Name, Email: au.Email, Verified: au.Verified,
			Commits: a.commits, ActiveDays: len(a.days), Additions: a.add, Deletions: a.del,
			MedianCommitSize:  median(a.sizes),
			TestRatio:         ratio(a.withTests, a.codeCommits),
			MessageQuality:    ratio(a.goodMsg, a.commits),
			ReworkRate:        ratio(a.rework, a.lines),
			OffHoursShare:     ratio(a.offHours+a.weekend, a.commits),
			MRMerged:          len(a.leadTimes),
			MRLeadTimeMedianH: median(a.leadTimes),
			ReviewsGiven:      a.reviews,
			IssuesClosed:      a.issuesClosed,
			FilesOwned:        owned[id],
		}
		if st.Name == "" {
			st.Name = "unknown"
		}
		s.Authors = append(s.Authors, st)
	}
	sort.Slice(s.Authors, func(i, j int) bool {
		ai, aj := s.Authors[i], s.Authors[j]
		if ai.Name == aj.Name {
			return ai.AuthorID < aj.AuthorID
		}
		return ai.Name < aj.Name
	})
	return s
}
