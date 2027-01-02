package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/provider"
)

type FlowEvent struct {
	At          time.Time
	Actor, Text string
	IID         int
	Subject     string
}
type Cycle struct {
	CanExtend                                   bool `json:",omitempty"`
	UnknownStart, AwaitingDetails               bool
	RequestID                                   int64
	RequestAt                                   time.Time
	RevokedResult                               string
	ID, IID                                     int
	Login, Result, URL, Comment, Delivery, Head string
	Start, Due, Finished                        time.Time
	Units                                       float64
	Extensions                                  []time.Time
	Late, Verified, External, Technical         bool
	Terms                                       ReviewPolicy
	ReviewID                                    int64
}

func (x *Cycle) active() bool { return x.Result == "" }
func (x *Cycle) done() bool   { return isReview(x.Result) }

type flowState struct {
	AutoAssign      bool              `json:",omitempty"`
	AutoRetry       map[int]time.Time `json:",omitempty"`
	ProjectBot      *projectBot       `json:",omitempty"`
	client          botClient
	Hidden          map[int]time.Time `json:",omitempty"`
	missingTimeline map[int]bool      // Derived from the current GitHub snapshot, never persisted.
	BotRetryAt      time.Time
	Pending         map[int]reviewIntent
	Policy          ReviewPolicy
	Members         map[string]*Member
	Cycles          []*Cycle
	Events          []FlowEvent
	Jobs            []*notice
}

func newFlow() *flowState {
	return &flowState{Policy: defaultPolicy(), Members: map[string]*Member{}, Pending: map[int]reviewIntent{}}
}
func (s *flowState) log(at time.Time, iid int, actor, text string) {
	s.logFor(at, iid, actor, "", text)
}
func (s *flowState) logFor(at time.Time, iid int, actor, subject, text string) {
	s.Events = append(s.Events, FlowEvent{at, actor, text, iid, subject})
}
func (s *flowState) remaining(login string, t time.Time, c ReviewPolicy) int {
	n := c.Monthly
	zone := c.location()
	for _, x := range s.Cycles {
		if x.Login == login {
			for _, u := range x.Extensions {
				if u.In(zone).Format("2006-01") == t.In(zone).Format("2006-01") {
					n--
				}
			}
		}
	}
	return max(0, n)
}
func (s *flowState) waitingForSync(iid int) bool {
	_, pending := s.Pending[iid]
	return pending || s.missingTimeline[iid] || !s.Hidden[iid].IsZero()
}

func (s *flowState) canExtend(x *Cycle, who string, now time.Time) bool {
	return !s.waitingForSync(x.IID) && who == x.Login && x.active() && !x.AwaitingDetails && now.Before(x.Due) && len(x.Extensions) < x.Terms.PerPR && s.remaining(who, now, x.Terms) > 0
}

func (s *flowState) extend(x *Cycle, who string, now, expected time.Time) error {
	c := x.Terms
	if !x.Due.Equal(expected) || !s.canExtend(x, who, now) {
		return invalid("продление недоступно или срок уже изменился")
	}
	x.Due = c.deadline(x.Due, c.Extra)
	x.Extensions = append(x.Extensions, now)
	s.logFor(now, x.IID, who, who, fmt.Sprintf("Продление на %d ч до %s", c.Extra, x.Due.Format(time.RFC3339)))
	s.enqueue(x, "extended", now)
	return nil
}

type FlowRow struct {
	localPlan                                bool
	HiddenAt                                 *time.Time `json:",omitempty"`
	current                                  map[string]*Cycle
	Teams                                    []string
	Confirming                               bool
	expectedRemote                           []string
	expectAck                                bool
	Reasons                                  []string
	NeedsSync                                bool
	lastChange                               time.Time
	IID                                      int
	Title, URL, Author, Tab, Previous, State string
	Created                                  time.Time
	Size                                     Size
	Cycles                                   []*Cycle
	Choices                                  []Choice
	History                                  []FlowEvent
	pr                                       *domain.Pull
	assigned                                 []string
}
type flowBoard struct {
	AutoAssign                      bool
	messages                        map[string]string
	PlannedDue                      time.Time
	Webhook                         bool
	Scarce                          map[string]int
	ExtensionDates                  []time.Time
	Repo, Role, Self, Warning, Name string
	Updated, RetryAt                time.Time
	Incomplete                      int
	GitHub, Bot, Publish            bool
	Policy                          ReviewPolicy
	People                          map[string]*Workload
	Rows                            []*FlowRow
	Counts                          map[string]int
	Total                           int
	Events                          []FlowEvent
	Link, Message                   string
	Preview                         []ImportRow
	Stats                           []Completion
	snapshot                        *reviewSnapshot
	state                           *flowState
	meta                            domain.PullCache
	index                           reviewIndex
	now                             time.Time
	halfLife                        int
	github                          bool
	byID                            map[int]*FlowRow
}
type Completion struct {
	UnknownStart bool
	Login        string
	At           time.Time
	Hours, Units float64
	OnTime       bool
	Extensions   int
}

func (s *flowState) begin(r *FlowRow, k string, at time.Time, external bool) *Cycle {
	x := &Cycle{ID: len(s.Cycles) + 1, IID: r.IID, Login: k, Start: at, Due: s.Policy.deadline(at, s.Policy.Hours), Terms: s.Policy, Units: r.Size.Units, Head: r.pr.HeadSHA, External: external, Delivery: "—"}
	s.Cycles = append(s.Cycles, x)
	r.Cycles = append(r.Cycles, x)
	return x
}

// Pulls and their review index are immutable until the next sync or assignment.
type reviewSnapshot struct {
	generation int64
	pulls      []*domain.Pull
	audit      []domain.Assignment
	cfg        domain.ReviewConfig
	meta       domain.PullCache
	skills     map[string][]string
}

func (a *App) reviewSnapshot(ctx context.Context, id int64) (*reviewSnapshot, error) {
	gen, e := a.Store.PullGeneration(ctx, id)
	if e != nil {
		return nil, e
	}
	if cached, ok := a.reviewSnapshots.Load(id); ok && gen != 0 && cached.(*reviewSnapshot).generation == gen {
		return cached.(*reviewSnapshot), nil
	}
	pulls, audit, cfg, m, e := a.Store.Pulls(ctx, id)
	if e != nil {
		return nil, e
	}
	skills := map[string][]string{}
	for i := len(pulls) - 1; i >= 0; i-- {
		for k, stack := range pulls[i].Stack {
			if _, ok := skills[k]; ok {
				continue
			}
			var langs []string
			for lang := range stack {
				if lang != "" {
					langs = append(langs, lang)
				}
			}
			slices.SortFunc(langs, func(a, b string) int {
				if stack[a] == stack[b] {
					return strings.Compare(a, b)
				}
				return stack[b] - stack[a]
			})
			skills[k] = langs
		}
	}
	snap := &reviewSnapshot{gen, pulls, audit, cfg, m, skills}
	if gen != 0 {
		a.reviewSnapshots.Store(id, snap)
	}
	return snap, nil
}

// The assignment trigger increments generation once. Any intervening sync
// advances it further, so the next read will reload the changed PRs.
func (a *App) cacheAssignment(id int64, current *reviewSnapshot, entry domain.Assignment) {
	if current == nil || current.generation == 0 {
		return
	}
	next := *current
	next.generation++
	next.audit = append(slices.Clip(current.audit), entry)
	a.reviewSnapshots.CompareAndSwap(id, current, &next)
}

func (a *App) loadBoard(ctx context.Context, p domain.Project, s *flowState, now time.Time) (*flowBoard, error) {
	snapshot, e := a.reviewSnapshot(ctx, p.ID)
	if e != nil {
		return nil, e
	}
	s.client, e = a.projectClient(s.ProjectBot)
	if e != nil {
		return nil, e
	}
	pulls, audit, cfg, m := snapshot.pulls, snapshot.audit, snapshot.cfg, snapshot.meta
	github := p.Provider != domain.ProviderT1Code && provider.NewGitHub(p.RepoURL, "") != nil
	f := &flowBoard{messages: p.ReviewMessages, snapshot: snapshot, Name: p.Name, Repo: p.RepoURL, Updated: m.Updated, RetryAt: m.RetryAt, Warning: m.Warning, GitHub: github, Publish: p.HasToken, Bot: s.bot().ready(), Policy: s.Policy, People: map[string]*Workload{}, Counts: map[string]int{}, state: s, meta: m, now: now, halfLife: cfg.HalfLife, github: github, byID: map[int]*FlowRow{}}
	f.AutoAssign = s.AutoAssign
	if github && m.AccessError != "" {
		f.Warning += " · Участники GitHub. " + m.AccessError
	}
	if github && m.Access == nil {
		f.Warning += " Нет списка участников GitHub. Проверьте токен и обновите PR."
	}
	add := func(k, name string) {
		if k == "" || f.People[k] != nil {
			return
		}
		d := s.Members[k]
		if d == nil {
			d = &Member{Profile: Profile{Login: k, Name: name, Status: "active"}}
		}
		w := &Workload{Saved: s.Members[k] != nil, Profile: d.Profile, Count: d.MaxReviews, Limit: d.MaxLoad, Connection: "Не подключён", Available: !d.unavailable(now, now, s.Policy), Skills: snapshot.skills[k]}
		w.Days, w.WeekDays = d.availableDays(now, s.Policy)
		if w.Count == 0 {
			w.Count = s.Policy.Count
		}
		if w.Limit == 0 {
			w.Limit = s.Policy.Load
		}
		if github && (!p.HasToken || m.Access[k] == 0 || d.GitID != 0 && m.Access[k] != d.GitID) {
			w.AccessMissing = true
			w.Available = false
		}
		if m.Blocked[k] || metrics.IsBot(domain.Author{Login: k, Name: w.Name}) {
			w.Available = false
		}
		if d.Chat != 0 {
			w.Connection = "Подключён"
		} else if d.Expires.After(now) {
			w.Connection = "Ожидает подключения"
		}
		f.People[k] = w
	}
	for k := range s.Members {
		add(k, k)
	}
	authors, e := a.Store.ListAuthors(ctx, p.ID)
	if e != nil {
		return nil, e
	}
	for _, au := range authors {
		k := authorKey(au, m)
		if (!github || !strings.HasPrefix(k, "git:")) && !m.Blocked[k] && !metrics.IsBot(au) {
			add(k, au.Name)
		}
	}
	for k := range m.Access {
		add(k, k)
	}
	last := map[int]domain.Assignment{}
	localPlan := map[int]bool{}
	for _, v := range audit {
		if v.Mode == "failed" {
			continue
		}
		// Локальный план на графе GitHub не открывает цикл, но выбор
		// пользователя нельзя заменять автоматической публикацией.
		localPlan[v.IID] = v.Mode == "local" && len(v.After) > 0
		if !github || v.Mode != "local" {
			last[v.IID] = v
		}
	}
	s.missingTimeline = make(map[int]bool)
	for _, pr := range pulls {
		if github && !pr.EventsOK {
			s.missingTimeline[pr.IID] = true
		}
		r := &FlowRow{Teams: pr.RemoteTeams, NeedsSync: !pr.EventsOK || !pr.FilesOK || pr.MissingCommits, IID: pr.IID, Title: pr.Title, URL: pr.URL, Author: pr.AuthorLogin, Created: pr.CreatedAt, State: pr.State, Size: s.Policy.size(pr), pr: pr, assigned: pr.Remote, expectedRemote: pr.Remote}
		r.localPlan = github && localPlan[pr.IID]
		if v, ok := last[r.IID]; ok && (v.Mode == "local" || v.At.After(pr.Fetched)) {
			r.assigned = v.After
			r.lastChange = v.At
			if v.Mode == "provider" {
				r.expectedRemote = v.After
				r.expectAck = true
			}

		}
		f.byID[r.IID] = r
		f.Rows = append(f.Rows, r)
	}
	for _, x := range s.Cycles {
		if r := f.byID[x.IID]; r != nil {
			r.Cycles = append(r.Cycles, x)
		}
	}
	for _, r := range f.Rows {
		if at, hidden := s.Hidden[r.IID]; hidden {
			r.Tab, r.HiddenAt = "hidden", &at
		} else {
			s.reconcile(r, now)
			s.resolveIntent(r, now)
		}
		f.Counts[r.Tab]++
	}
	var snapshots []*domain.Pull
	for _, r := range f.Rows {
		snapshots = append(snapshots, r.pr)
	}
	f.index = buildReviewIndex(snapshots)
	for _, x := range s.Cycles {
		add(x.Login, x.Login)
		w := f.People[x.Login]
		if w == nil {
			continue
		}
		if x.active() {
			if f.byID[x.IID] == nil || f.byID[x.IID].Tab == "hidden" {
				continue
			}
			if github && !now.Before(x.Due) && (m.Warning != "" || !f.byID[x.IID].pr.EventsOK || now.Sub(f.byID[x.IID].pr.Fetched) > 15*time.Minute) {
				x.Technical = true
			}
			w.Active++
			w.Load += x.Units
			if !x.AwaitingDetails && !s.waitingForSync(x.IID) && !now.Before(x.Due) {
				w.Late++
				if x.Verified {
					w.Violations++
				}
			}
			if x.Delivery == "Ошибка отправки" {
				w.Connection = x.Delivery
			}
		}
		if x.done() {
			// Completion cycles track workload, not code understanding.
			// Provider decisions, not a mutable notification or local status,
			// feed the separate expertise index above.
			if x.Finished.After(now.AddDate(0, 0, -30)) {
				if x.Verified && x.Finished.After(x.Due) {
					w.Violations++
				}
				w.Month++
				w.CompletedUnits += x.Units
			}
			if x.Finished.After(now.AddDate(0, 0, -7)) {
				w.Week++
				w.WeekUnits += x.Units
			}
			f.Stats = append(f.Stats, Completion{x.UnknownStart, x.Login, x.Finished, x.Finished.Sub(x.Start).Hours(), x.Units, !x.Finished.After(x.Due), len(x.Extensions)})
		}
	}
	used := map[string]int{}
	zone := s.Policy.location()
	month := now.In(zone).Format("2006-01")
	for _, x := range s.Cycles {
		for _, at := range x.Extensions {
			if at.In(zone).Format("2006-01") == month {
				used[x.Login]++
			}
		}
	}
	for k, w := range f.People {
		w.Remaining = max(0, s.Policy.Monthly-used[k])
	}
	return f, nil
}
