package web

import (
	"net/http"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

type reportsView struct {
	Base
	Filter  Filter
	Teams   []domain.Team
	Reports []domain.StoredReport
	TeamMap map[int64]string
}

func (h *Handler) reports(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	f, _, err := parseFilter(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rs, err := h.App.Store.ListReports(r.Context(), p.ID, 100)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	teams, err := h.App.Store.ListTeams(r.Context(), p.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := reportsView{Base: h.base(r, "Отчёты — "+p.Name), Filter: f, Teams: teams, Reports: rs, TeamMap: map[int64]string{}}
	for _, t := range teams {
		v.TeamMap[t.ID] = t.Name
	}
	v.Project, v.Tab = p, "reports"
	v.Links = f.projectLinks(p.ID)

	if f.TeamID != 0 {
		if _, err := h.App.Store.GetTeam(r.Context(), p.ID, f.TeamID); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	h.render(w, r, http.StatusOK, "reports.html", v)
}

func (h *Handler) createReport(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	period, err := app.ParsePeriod(r.PostFormValue("from"), r.PostFormValue("to"), time.Now())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	teamID, err := httpx.ParseTeamID(r.PostFormValue("team"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if _, err := h.App.GenerateReport(r.Context(), p.ID, period, teamID, "manual"); err != nil {
		h.fail(w, r, err)
		return
	}
	f := Filter{From: period.From.Format("2006-01-02"), To: period.To.Add(-time.Second).Format("2006-01-02"), TeamID: teamID}
	redirect(w, r, f.projectLinks(p.ID).Reports, "report")
}

func (h *Handler) report(w http.ResponseWriter, r *http.Request) {
	if err := httpx.ServeReport(w, r, h.App, "html"); err != nil {
		h.fail(w, r, err)
	}
}
