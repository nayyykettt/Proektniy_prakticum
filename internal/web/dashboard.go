package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"teampulse/internal/analysis"
	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
	"teampulse/internal/metrics"
	"teampulse/internal/report"
	"teampulse/internal/zerocracy"
)

type dashboardView struct {
	Base
	Filter              Filter
	Teams               []domain.Team
	Data                *report.Data
	KPIs                []KPI
	Risks               []analysis.Recommendation
	Quality             *analysis.QualityScore
	Metrics             []MetricRow
	DeliveryMetrics     []MetricRow
	Heatmap             []HeatRow
	Charts              ChartData
	Points              map[int64]int
	Events              []zerocracy.Event
	AuthorNames         map[int64]string
	Running             bool
	AuthorView          bool
	AuthorID            int64
	LastCommitAt        *time.Time
	DataURL             string
	DataURLWholeProject bool // explicit unfiltered fallback when historical team has no commit
	ShareURL            string
	ShareToken          string
	WorkStart           int // рамка рабочего дня на тепловой карте
	WorkEnd             int
	Scoring             *scoringForm
}

func (h *Handler) dashboard(w http.ResponseWriter, r *http.Request) {
	h.analysisPage(w, r, 0, nil)
}

func (h *Handler) author(w http.ResponseWriter, r *http.Request) {
	aid, err := httpx.PathID(r, "aid")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.analysisPage(w, r, aid, nil)
}

func (h *Handler) sharedContribution(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	subject, ok := h.App.Box.ParseSession(r.URL.Query().Get("token"))
	parts := strings.Split(subject, ":")
	if !ok || len(parts) != 3 || parts[0] != "contribution-v2" {
		h.errorPage(w, r, http.StatusNotFound, "Ссылка недействительна или истекла. Попросите владельца проекта прислать новую.")
		return
	}
	pid, errP := strconv.ParseInt(parts[1], 10, 64)
	aid, errA := strconv.ParseInt(parts[2], 10, 64)
	if errP != nil || errA != nil || pid <= 0 || aid <= 0 {
		h.fail(w, r, domain.ErrNotFound)
		return
	}
	r.SetPathValue("id", parts[1])
	h.analysisPage(w, r, aid, nil)
}

func (h *Handler) analysisPage(w http.ResponseWriter, r *http.Request, authorID int64, draft *scoringForm) {
	shared := r.URL.Path == "/shared/contribution"
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	f, period, err := parseDashboardFilter(r.URL.Query(), authorID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	scope := app.Scope{TeamID: f.TeamID, AuthorID: authorID}
	d, err := h.App.Analyze(r.Context(), p.ID, period, scope)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var teams []domain.Team
	if !shared {
		teams, err = h.App.Store.ListTeams(r.Context(), p.ID)
		if err != nil {
			h.fail(w, r, err)
			return
		}
	}
	v := dashboardView{
		Base: h.base(r, p.Name), Filter: f, Teams: teams, Data: d, Running: h.App.IsRunning(p.ID),
		AuthorView: authorID != 0, AuthorID: authorID, Points: map[int64]int{}, AuthorNames: map[int64]string{},
		WorkStart: h.App.Cfg.WorkdayStart, WorkEnd: h.App.Cfg.WorkdayEnd,
	}

	v.Project, v.Tab, v.Refresh = p, "overview", v.Running
	switch {
	case authorID != 0, draft != nil, r.URL.Query().Get("msg") == "scoring", r.URL.Query().Get("view") == "team":
		v.Tab = "team"
	case r.URL.Query().Get("view") == "analytics":
		v.Tab = "analytics"
	}
	v.Links = f.projectLinks(p.ID)

	v.Shared = shared
	status := h.configureDashboard(w, r, &v, draft)
	if d.Snapshot.Summary.Commits == 0 {
		if err := h.linkLastActivity(r, &v); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	if authorID != 0 {
		v.Title = strings.TrimPrefix(d.Scope, "Разработчик: ") + " — " + p.Name
	}
	v.populateMetrics()
	h.render(w, r, status, "dashboard.html", v)
}

func (h *Handler) configureDashboard(w http.ResponseWriter, r *http.Request, v *dashboardView, draft *scoringForm) int {
	status := http.StatusOK
	if !v.Shared && !v.AuthorView {
		v.Quality = v.Data.Quality
		v.Scoring = draft
		if draft == nil {
			v.Scoring = newScoringForm(&v.Data.Contribution.Policy)
			if r.URL.Query().Get("msg") == "scoring" {
				v.Scoring.Message, v.Flash = v.Flash, ""
			}
		} else {
			status, v.Refresh = http.StatusBadRequest, false
			v.CurrentURL = v.Links.Team
		}
		v.Scoring.Action = fmt.Sprintf("/projects/%d/scoring?%s#scoring-policy", v.Project.ID, v.Filter.Query())
	}
	if v.Shared {
		v.ShareToken = r.URL.Query().Get("token")
		v.Running, v.Refresh = false, false
	} else if v.AuthorView {
		w.Header().Set("Cache-Control", "no-store")
		// shortcut: индивидуального отзыва ссылок нет, добавить хранимые разрешения при необходимости досрочного отзыва.
		token := h.App.Box.NewSession(fmt.Sprintf("contribution-v2:%d:%d", v.Project.ID, v.AuthorID), 7*24*time.Hour)
		v.ShareURL = "/shared/contribution?" + v.Filter.Query() + "&token=" + url.QueryEscape(token)
	}
	return status
}

func (h *Handler) linkLastActivity(r *http.Request, v *dashboardView) error {
	ctx := r.Context()
	authors, err := h.App.Store.ListAuthors(ctx, v.Project.ID)
	if err != nil {
		return err
	}
	latest := func(dates map[int64]time.Time) *time.Time {
		var last *time.Time
		for _, au := range authors {
			at, ok := dates[au.ID]
			if !ok || metrics.IsBot(au) || (v.AuthorID != 0 && au.ID != v.AuthorID) {
				continue
			}
			if last == nil || at.After(*last) {
				utc := at.UTC()
				last = &utc
			}
		}
		return last
	}

	if v.Filter.TeamID != 0 {
		dates, err := h.App.Store.LastTeamCommitDates(ctx, v.Project.ID, v.Filter.TeamID)
		if err != nil {
			return err
		}
		v.LastCommitAt = latest(dates)
	}
	if v.LastCommitAt == nil {
		dates, err := h.App.Store.LastCommitDates(ctx, v.Project.ID)
		if err != nil {
			return err
		}
		v.LastCommitAt = latest(dates)
		// Never label project-wide history as activity of a historical team
		// when there was no observed membership at the time of those commits.
		v.DataURLWholeProject = v.Filter.TeamID != 0 && v.LastCommitAt != nil
	}
	if v.LastCommitAt != nil {
		dataFilter := v.Filter
		if v.DataURLWholeProject {
			dataFilter.TeamID = 0
		}
		dataFilter.From = v.LastCommitAt.AddDate(0, 0, -29).Format(time.DateOnly)
		dataFilter.To = v.LastCommitAt.Format(time.DateOnly)
		action := fmt.Sprintf("/projects/%d", v.Project.ID)
		if v.AuthorID != 0 {
			action += fmt.Sprintf("/authors/%d", v.AuthorID)
		}
		if v.Shared {
			action = "/shared/contribution"
		}
		v.DataURL = action + "?" + dataFilter.Query()
		if !v.AuthorView {
			v.DataURL += "&view=" + v.Tab
		}
		if v.Shared {
			v.DataURL += "&token=" + url.QueryEscape(v.ShareToken)
		}
	}
	return nil
}

func (v *dashboardView) populateMetrics() {
	d := v.Data
	if v.Tab == "overview" {
		v.KPIs = metricTiles(d, []string{"commits", "test_ratio"})
		v.Heatmap = heatmap(d.Snapshot.Heatmap)
		for _, rec := range d.Recommendations {
			if rec.Severity == analysis.Critical || rec.Severity == analysis.Warning {
				v.Risks = append(v.Risks, rec)
				if len(v.Risks) == 3 {
					break
				}
			}
		}
		v.Charts = charts(d)
		return
	}
	if v.AuthorView {
		v.KPIs = authorKPIs(d)
	} else if v.Tab == "analytics" {
		v.KPIs = metricTiles(d, []string{"test_ratio", "rework_rate", "bus_factor"})
	}
	for _, row := range metricRows(d.Trends) {
		if row.Group == metrics.DeliveryGroup {
			if !v.Shared {
				v.DeliveryMetrics = append(v.DeliveryMetrics, row)
			}
		} else {
			v.Metrics = append(v.Metrics, row)
		}
	}
	v.Heatmap = heatmap(d.Snapshot.Heatmap)
	for _, s := range d.Contribution.Scores {
		v.Points[s.AuthorID] = s.AcceptedPoints
		v.AuthorNames[s.AuthorID] = s.Name
	}
	for _, a := range d.Snapshot.Authors {
		v.AuthorNames[a.AuthorID] = a.Name
	}
	v.Events = d.Contribution.Events
	if len(v.Events) > 50 {
		v.Events = v.Events[:50]
	}
	v.Charts = charts(d)
}
