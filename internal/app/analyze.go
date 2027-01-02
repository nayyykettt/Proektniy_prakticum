package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"teampulse/internal/analysis"
	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/report"
	"teampulse/internal/zerocracy"
)

// Scope — срез анализа: весь проект, команда или один разработчик.
type Scope struct {
	TeamID   int64
	AuthorID int64
}

// Analyze рассчитывает метрики, тренды, рекомендации и вклад за период.
func (a *App) Analyze(ctx context.Context, projectID int64, period domain.Period, scope Scope) (*report.Data, error) {
	return a.AnalyzeWithHistory(ctx, projectID, period, scope, nil)
}

// AnalyzeWithHistory позволяет выгрузить исходные данные без повторного
// чтения истории. visit получает данные без ботов, включая предысторию для
// расчёта владения кодом. Сохранять следует только выбранный период.
func (a *App) AnalyzeWithHistory(ctx context.Context, projectID int64, period domain.Period, scope Scope, visit func(*domain.Dataset)) (*report.Data, error) {
	if err := period.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrInvalid, err)
	}
	p, err := a.Store.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	policy := a.Policy
	if p.ScoringPolicy != "" {
		policy = zerocracy.Policy{}
		if err := json.Unmarshal([]byte(p.ScoringPolicy), &policy); err != nil {
			return nil, fmt.Errorf("политика оценки проекта %d: %w", projectID, err)
		}
	}
	filter, label, err := a.resolveScope(ctx, projectID, scope)
	if err != nil {
		return nil, err
	}
	opt := a.MetricOptions()
	prevPeriod := period.Previous()
	from := prevPeriod.From.Add(-opt.ReworkWindow)
	if start := prevPeriod.To.Add(-opt.OwnershipWindow); start.Before(from) {
		from = start
	}
	ds, err := a.Store.LoadWindow(ctx, projectID, from, period.To, true)
	if err != nil {
		return nil, err
	}
	ds.Delivery, err = a.Store.LoadDeliveryWindow(ctx, projectID, domain.Period{From: prevPeriod.From, To: period.To})
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	ds.Delivery.ObservedAt = now
	if scope.TeamID != 0 && scope.AuthorID == 0 {
		members, err := a.Store.TeamMemberships(ctx, projectID, scope.TeamID)
		if err != nil {
			return nil, err
		}
		ds = ds.ForMemberships(members)
		label += " (только наблюдавшийся состав)"
		filter = metrics.Filter{}
		// Include everyone with observed membership in either comparison interval.
		for _, m := range members {
			if m.From.Before(period.To) && (m.To == nil || m.To.After(from)) {
				filter[m.AuthorID] = true
			}
		}
	}
	var agents *analysis.AgentProfile
	if scope.AuthorID == 0 {
		agents = analysis.AnalyzeAgents(ds, period, filter)
	}
	ds = metrics.WithoutBots(ds) // активность ботов (dependabot, renovate, CI) не относится к работе команды
	snap := metrics.Compute(ds, period, filter, opt)
	prev := metrics.Compute(ds, prevPeriod, filter, opt)
	trends := analysis.Trends(snap.Summary, prev.Summary)
	d := &report.Data{
		Project:          p,
		Scope:            label,
		Period:           period,
		GeneratedAt:      now,
		Snapshot:         snap,
		PreviousDelivery: prev.Delivery,
		Trends:           trends,
		Recommendations:  analysis.Recommend(snap, trends),
		Contribution:     contribution(ds, period, scope, filter, policy),
	}
	for id, author := range ds.Authors {
		if (filter == nil || filter[id]) && !metrics.IsBot(author) {
			d.DeliveryRoster = append(d.DeliveryRoster, author.Name)
		}
	}
	sort.Strings(d.DeliveryRoster)
	if scope.AuthorID == 0 {
		d.Agents = agents
		d.QualityProfile = analysis.QualityProfile(snap, prev)
		if p.SyncStatus != domain.SyncPartial && p.SyncStatus != domain.SyncFailed {
			d.Quality = analysis.AssessSnapshotQuality(snap)
			d.PreviousQuality = analysis.AssessSnapshotQuality(prev)
		}
		if scope.TeamID == 0 {
			d.Suggestions = zerocracy.Suggest(ds, period.To, filter, 20)
		}
	} else {
		// Bus factor описывает команду: для одного человека он всегда 1 и вводит в заблуждение.
		recs := d.Recommendations[:0]
		for _, r := range d.Recommendations {
			if r.Metric != "bus_factor" {
				recs = append(recs, r)
			}
		}
		d.Recommendations = recs
	}
	if visit != nil {
		visit(ds)
	}
	return d, nil
}

// В карточке показываем долю автора в проекте, сохраняя только его события.
func contribution(ds *domain.Dataset, period domain.Period, scope Scope, filter metrics.Filter, policy zerocracy.Policy) zerocracy.Contribution {
	if scope.AuthorID == 0 {
		if ds.TeamMemberships != nil {
			return zerocracy.Evaluate(ds, period, nil, policy)
		}
		return zerocracy.Evaluate(ds, period, filter, policy)
	}
	all := zerocracy.Evaluate(ds, period, nil, policy)
	result := zerocracy.Contribution{Policy: policy, Mode: all.Mode}
	for _, s := range all.Scores {
		if s.AuthorID == scope.AuthorID {
			result.Scores = []zerocracy.Score{s}
			result.Total = s.Points
			result.AcceptedTotal = s.AcceptedPoints
			result.LegacyTotal = s.LegacyPoints
			break
		}
	}
	for _, e := range all.Events {
		if e.AuthorID == scope.AuthorID {
			result.Events = append(result.Events, e)
		}
	}
	for _, pending := range all.Provisional {
		if pending.AuthorID == scope.AuthorID {
			result.Provisional = append(result.Provisional, pending)
		}
	}
	for _, late := range all.Overdue {
		if late.AuthorID == scope.AuthorID {
			result.Overdue = append(result.Overdue, late)
		}
	}
	return result
}

func (a *App) resolveScope(ctx context.Context, projectID int64, s Scope) (metrics.Filter, string, error) {
	switch {
	case s.AuthorID != 0:
		authors, err := a.Store.ListAuthors(ctx, projectID)
		if err != nil {
			return nil, "", err
		}
		for _, au := range authors {
			if au.ID == s.AuthorID {
				return metrics.Filter{au.ID: true}, "Разработчик: " + au.Name, nil
			}
		}
		return nil, "", domain.ErrNotFound
	case s.TeamID != 0:
		t, err := a.Store.GetTeam(ctx, projectID, s.TeamID)
		if err != nil {
			return nil, "", err
		}
		f := metrics.Filter{}
		for _, id := range t.MemberIDs {
			f[id] = true
		}
		return f, "Команда: " + t.Name, nil
	}
	return nil, "Весь проект", nil
}

// GenerateReport формирует и сохраняет отчёт; формат выбирается при выгрузке.
func (a *App) GenerateReport(ctx context.Context, projectID int64, period domain.Period, teamID int64, trigger string) (domain.StoredReport, error) {
	d, err := a.Analyze(ctx, projectID, period, Scope{TeamID: teamID})
	if err != nil {
		return domain.StoredReport{}, err
	}
	payload, err := json.Marshal(d)
	if err != nil {
		return domain.StoredReport{}, err
	}
	r := domain.StoredReport{ProjectID: projectID, TeamID: teamID, From: period.From, To: period.To, Trigger: trigger, Payload: payload}
	if err := a.Store.SaveReport(ctx, &r); err != nil {
		return r, err
	}
	a.Log.Info("отчёт сформирован", "project", projectID, "report", r.ID, "trigger", trigger)
	return r, nil
}

// LoadReport читает сохранённый отчёт.
func (a *App) LoadReport(ctx context.Context, id int64) (*report.Data, domain.StoredReport, error) {
	r, err := a.Store.GetReport(ctx, id)
	if err != nil {
		return nil, r, err
	}
	var d report.Data
	if err := json.Unmarshal(r.Payload, &d); err != nil {
		return nil, r, fmt.Errorf("отчёт %d повреждён: %w", id, err)
	}
	if d.Quality != nil && d.Quality.Maximum != 100 {
		d.Quality = analysis.QualityFromFactors(d.Quality.Factors)
	}
	return &d, r, nil
}

// DefaultPeriod — последние days дней, включая сегодняшний (UTC).
func DefaultPeriod(days int, now time.Time) domain.Period {
	now = now.UTC()
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	return domain.Period{From: end.AddDate(0, 0, -days), To: end}
}

// ParsePeriod разбирает даты YYYY-MM-DD (to — включительно).
func ParsePeriod(from, to string, now time.Time) (domain.Period, error) {
	const defaultDays = 30
	p := DefaultPeriod(defaultDays, now)
	if to != "" {
		t, err := time.Parse(time.DateOnly, to)
		if err != nil {
			return p, fmt.Errorf("%w: дата конца должна быть в формате ГГГГ-ММ-ДД", domain.ErrInvalid)
		}
		p = DefaultPeriod(defaultDays, t)
	}
	if from != "" {
		var err error
		p.From, err = time.Parse(time.DateOnly, from)
		if err != nil {
			return p, fmt.Errorf("%w: дата начала должна быть в формате ГГГГ-ММ-ДД", domain.ErrInvalid)
		}
	}
	if err := p.Validate(); err != nil {
		return p, fmt.Errorf("%w: %v", domain.ErrInvalid, err)
	}
	return p, nil
}
