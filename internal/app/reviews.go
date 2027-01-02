package app

import (
	"context"
	"slices"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/provider"
)

type PullRow struct {
	*domain.Pull
	Assigned                    []string
	Mode, Status, Level         string
	Active, Pending, ReviewData bool
	Audit                       []domain.Assignment
	Ranking                     []Candidate
	Times                       map[string]float64
	Start                       time.Time
}

type ReviewBoard struct {
	Rows                                               []*PullRow
	People                                             map[string]*Reviewer
	Config                                             domain.ReviewConfig
	Updated                                            time.Time
	Warning, Provider                                  string
	CanPublish                                         bool
	Open, Unassigned, Pending, Reviewing, Late, Sample int
	Mean, Median                                       *float64
	From, To                                           time.Time
}

func isReview(k string) bool { return k == "review" || k == "approved" || k == "changes" }
func reviewMedian(v []float64) *float64 {
	if len(v) == 0 {
		return nil
	}
	slices.Sort(v)
	n := len(v)
	m := (v[n/2] + v[(n-1)/2]) / 2
	return &m
}

func (b *ReviewBoard) add(key, name string) {
	if key == "" || b.People[key] != nil || metrics.IsBot(domain.Author{Name: name, Login: key}) {
		return
	}
	if name == "" {
		name = key
	}
	r := &Reviewer{Key: key, Name: name, Login: key}
	if strings.HasPrefix(key, "git:") {
		r.Login = ""
	}
	b.People[key] = r
}

func (a *App) ReviewBoard(ctx context.Context, id int64, now time.Time) (ReviewBoard, error) {
	return a.ReviewPeriod(ctx, id, now, 30)
}

func (a *App) ReviewPeriod(ctx context.Context, id int64, now time.Time, days int) (ReviewBoard, error) {
	if days < 1 || days > 365 {
		return ReviewBoard{}, invalid("период от 1 до 365 дней")
	}
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return ReviewBoard{}, err
	}
	pulls, audit, cfg, meta, err := a.Store.Pulls(ctx, id)
	if err != nil {
		return ReviewBoard{}, err
	}
	var visibility struct{ Hidden map[int]time.Time }
	if _, err := a.Store.ReadFlow(ctx, id, &visibility, false); err != nil {
		return ReviewBoard{}, err
	}
	pulls = slices.DeleteFunc(pulls, func(pr *domain.Pull) bool {
		_, hidden := visibility.Hidden[pr.IID]
		return hidden
	})
	b := ReviewBoard{People: map[string]*Reviewer{}, Rows: []*PullRow{}, Config: cfg, Updated: meta.Updated, Warning: meta.Warning, From: now.AddDate(0, 0, -days), To: now}
	if p.Provider == domain.ProviderT1Code {
		b.Provider = "Т1 Код"
	} else if provider.NewGitHub(p.RepoURL, "") != nil {
		b.Provider = "GitHub"
	}
	b.CanPublish = b.Provider != "" && p.HasToken
	authors, err := a.Store.ListAuthors(ctx, id)
	if err != nil {
		return b, err
	}
	for _, au := range authors {
		if !metrics.IsBot(au) {
			b.add(authorKey(au, meta), au.Name)
			if au.Login != "" {
				b.add(strings.ToLower(au.Login), au.Login)
			}
		}
	}
	changes := map[int][]domain.Assignment{}
	for _, v := range audit {
		changes[v.IID] = append(changes[v.IID], v)
	}
	for _, pr := range pulls {
		b.add(pr.AuthorLogin, pr.AuthorName)
		for _, k := range pr.Remote {
			b.add(k, k)
		}
		for _, e := range pr.Events {
			if isReview(e.Kind) {
				b.add(e.Actor, e.Actor)
			}
		}
	}
	for k := range meta.Blocked {
		delete(b.People, k)
	}
	var sample []float64
	var sum float64
	for _, pr := range pulls {
		row := &PullRow{Pull: pr, Audit: changes[pr.IID], Times: map[string]float64{}, Assigned: pr.Remote, Mode: "provider", Start: pr.CreatedAt}
		b.measure(row)
		if seconds, ok := row.Times["first"]; ok && !pr.CreatedAt.Before(b.From) && !pr.CreatedAt.After(now) {
			sample = append(sample, seconds)
			sum += seconds
		}
		b.Rows = append(b.Rows, row)
	}
	b.Sample = len(sample)
	if b.Sample > 0 {
		mean := sum / float64(b.Sample)
		b.Mean = &mean
		b.Median = reviewMedian(sample)
	}
	for _, r := range b.People {
		r.Median = reviewMedian(r.Responses)
	}
	idx := buildReviewIndex(pulls)
	for _, r := range b.Rows {
		r.Ranking, r.ReviewData = rankPull(r.Pull, idx, b.People, cfg)
		// These private ranking inputs are not rendered in the file graph.
		r.Stack, r.DirectoryHistory = nil, nil
	}
	return b, nil
}

func (b *ReviewBoard) measure(r *PullRow) {
	r.FirstReviewAt = nil
	events := slices.Clone(r.Events)
	fetched := r.Fetched
	if fetched.IsZero() {
		fetched = b.Updated
	}
	for _, change := range r.Audit {
		if change.Mode == "failed" {
			continue
		}
		if change.Mode == "local" || change.At.After(fetched) {
			r.Assigned = change.After
		} else {
			r.Assigned = r.Remote
		}
		r.Mode = change.Mode
		if change.Mode == "provider" && change.At.After(fetched) {
			r.Remote = change.After
		}
		for _, k := range change.After {
			if !slices.Contains(change.Before, k) {
				events = append(events, domain.ReviewEvent{Kind: "assign", Actor: change.Actor, Target: k, At: change.At})
			}
		}
		for _, k := range change.Before {
			if !slices.Contains(change.After, k) {
				events = append(events, domain.ReviewEvent{Kind: "remove", Actor: change.Actor, Target: k, At: change.At})
			}
		}
	}
	slices.SortStableFunc(events, func(a, b domain.ReviewEvent) int { return a.At.Compare(b.At) })
	// В интерфейсе локальные назначения уже показаны в журнале с прежним составом.

	assigned := map[string]time.Time{}
	answered, completed := map[string]bool{}, map[string]bool{}
	r.Status = "unassigned"
	if len(r.Assigned) > 0 {
		r.Status = "assigned"
	}
	var repeat time.Time
	set := func(k string, start, end time.Time) {
		if _, ok := r.Times[k]; !ok && !end.Before(start) {
			r.Times[k] = end.Sub(start).Seconds()
		}
	}
	for _, e := range events {
		if e.At.Before(r.CreatedAt) {
			continue
		}
		switch e.Kind {
		case "ready":
			r.Start = e.At
		case "remove":
			delete(assigned, e.Target)
		case "assign":
			set("assignment", r.CreatedAt, e.At)
			assigned[e.Target] = e.At
			answered[e.Target] = false
			if r.FirstReviewAt != nil {
				r.Status = "again"
				repeat = e.At
			}
		case "revision":
			if r.Status == "changes" {
				r.Status = "again"
				repeat = e.At
			}
		case "review", "approved", "changes":
			if !eligible(r.Pull, e.Actor) || metrics.IsBot(domain.Author{Login: e.Actor}) {
				continue
			}
			if r.FirstReviewAt == nil && r.EventsOK {
				at := e.At
				r.FirstReviewAt = &at
				set("first", r.CreatedAt, e.At)
				if r.Start.After(r.CreatedAt) {
					set("ready", r.Start, e.At)
				}
			}
			if !repeat.IsZero() {
				set("repeat", repeat, e.At)
				repeat = time.Time{}
			}
			r.Status = e.Kind
			if e.Kind == "approved" {
				set("approval", r.CreatedAt, e.At)
			}
			reviewer := b.People[e.Actor]
			if reviewer != nil && !e.At.Before(b.From) && !e.At.After(b.To) && !completed[e.Actor] {
				reviewer.Done++
				completed[e.Actor] = true
			}
			if t, ok := assigned[e.Actor]; ok && !answered[e.Actor] {
				set("response", t, e.At)
				if reviewer != nil && !e.At.Before(b.From) && !e.At.After(b.To) {
					reviewer.Responses = append(reviewer.Responses, e.At.Sub(t).Seconds())
				}
			}
			answered[e.Actor] = true
		}
	}
	if r.MergedAt != nil {
		set("merge", r.CreatedAt, *r.MergedAt)
	}
	if r.State != "opened" {
		r.Status = r.State
		return
	}
	b.Open++
	if r.Draft {
		r.Status = "draft"
		return
	}
	r.Active = true
	if !r.EventsOK {
		r.Status = "unknown"
	} else if r.FirstReviewAt == nil {
		r.Pending = true
		b.Pending++
		if len(r.Assigned) == 0 {
			b.Unassigned++
		}
		hours := b.To.Sub(r.Start).Hours()
		switch {
		case hours > float64(b.Config.Hours[2]):
			r.Level = "late"
			b.Late++
		case hours >= float64(b.Config.Hours[1]):
			r.Level = "long"
		case hours >= float64(b.Config.Hours[0]):
			r.Level = "attention"
		default:
			r.Level = "normal"
		}
	} else if r.Status != "approved" {
		b.Reviewing++
	}
	for _, key := range r.Assigned {
		if person := b.People[key]; person != nil {
			person.Active++
			if !answered[key] {
				person.Waiting++
				if r.Level == "late" || !assigned[key].IsZero() && b.To.Sub(assigned[key]).Hours() > float64(b.Config.Hours[2]) {
					person.Late++
				}
			}
		}
	}
}

func (a *App) ReviewSettings(ctx context.Context, id int64, c domain.ReviewConfig) error {
	if c.Hours[0] < 1 || c.Hours[1] <= c.Hours[0] || c.Hours[2] <= c.Hours[1] || c.Overload < 1 || c.HalfLife < 1 {
		return invalid("проверьте пороги и период полураспада")
	}
	total := 0.0
	for i, v := range c.Weights {
		if v < 0 || v > 100 {
			return invalid("веса от 0 до 100")
		}
		if i != 3 {
			total += v
		}
	}
	if total == 0 {
		return invalid("укажите вес хотя бы одного критерия кроме ревью")
	}
	return a.Store.SaveReviewConfig(ctx, id, c)
}

func (a *App) AssignReview(ctx context.Context, id int64, iid int, actor string, before, after []string, publish bool) error {
	return a.assignReview(ctx, id, iid, actor, before, after, publish, "", "")
}

// OfflineReview сохраняет только внутреннее назначение. Повтор после
// потери ответа распознаётся по журналу под той же блокировкой проекта.
func (a *App) OfflineReview(ctx context.Context, id int64, iid int, actor string, before, after []string, operation, head string) error {
	if operation == "" || slices.Equal(before, after) {
		return domain.ErrInvalid
	}
	return a.assignReview(ctx, id, iid, actor, before, after, false, operation, head)
}

func (a *App) assignReview(ctx context.Context, id int64, iid int, actor string, before, after []string, publish bool, operation, head string) error {
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return err
	}
	if publish && p.Provider != domain.ProviderT1Code && provider.NewGitHub(p.RepoURL, "") != nil {
		// Local selections remain available to the file graph, but only
		// confirmed GitHub changes become new assignments with deadlines.
		q := FlowRequest{IID: iid, Action: "cancel", legacy: true, before: before}
		for _, k := range after {
			if !slices.Contains(before, k) {
				if q.Login != "" {
					return invalid("назначайте по одному ревьюеру")
				}
				q.Action = "assign"
				q.Login = k
			}
		}
		for _, k := range before {
			if !slices.Contains(after, k) {
				if q.replace != "" {
					return invalid("снимайте по одному назначению")
				}
				q.replace = k
			}
		}
		_, err = a.ReviewFlow(ctx, p, actor, true, q)
		return err
	}
	if !a.acquire(id) {
		return domain.ErrSyncActive
	}
	defer a.release(id)
	b, err := a.ReviewBoard(ctx, id, time.Now().UTC())
	if err != nil {
		return err
	}
	for _, r := range b.Rows {
		if r.IID != iid {
			continue
		}
		if operation != "" {
			for _, e := range r.Audit {
				if e.Operation == operation {
					if e.Actor == actor && slices.Equal(e.Before, before) && slices.Equal(e.After, after) {
						return nil
					}
					return domain.ErrConflict
				}
			}
			if head != r.HeadSHA {
				return invalid("версия PR изменилась")
			}
		}
		if !r.Active || !slices.Equal(before, r.Assigned) {
			return invalid("состояние PR изменилось, обновите очередь")
		}
		seen := map[string]bool{}
		for _, k := range after {
			if seen[k] || b.People[k] == nil || !eligible(r.Pull, k) || publish && b.People[k].Login == "" {
				return invalid("проверьте состав ревьюеров и наличие логинов провайдера")
			}
			seen[k] = true
		}
		entry := domain.Assignment{Operation: operation, IID: iid, Actor: actor, At: time.Now().UTC(), Before: before, After: after, Mode: "local"}
		if publish {
			if !b.CanPublish {
				return invalid("нет подключения с токеном")
			}
			p, err := a.Store.GetProject(ctx, id)
			if err != nil {
				return err
			}
			token, err := a.Box.Decrypt(p.TokenEnc)
			if err != nil {
				return err
			}
			v, err := a.NewProvider(p, token)
			if err != nil {
				return err
			}
			client, _ := v.(provider.ReviewerAssigner)
			if client == nil {
				return invalid("назначение не поддерживается")
			}
			entry.Mode = "provider"
			if err := client.Assign(ctx, iid, r.Remote, after); err != nil {
				entry.Mode = "failed"
				if saveErr := a.Store.RecordAssignment(context.WithoutCancel(ctx), id, entry); saveErr != nil {
					return saveErr
				}
				return invalid("провайдер не подтвердил назначение. Обновите PR и проверьте права. Можно назначить локально")
			}
		}
		return a.Store.RecordAssignment(context.WithoutCancel(ctx), id, entry)
	}
	return domain.ErrNotFound
}
