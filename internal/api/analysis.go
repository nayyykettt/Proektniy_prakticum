package api

import (
	"net/http"
	"time"

	"teampulse/internal/analysis"
	"teampulse/internal/app"
	"teampulse/internal/httpx"
	"teampulse/internal/metrics"
	"teampulse/internal/report"
)

// analyze — общий разбор параметров ?from=&to=&team= и расчёт.
func (h *Handler) analyze(w http.ResponseWriter, r *http.Request, scope app.Scope) (*report.Data, bool) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return nil, false
	}
	q := r.URL.Query()
	period, err := app.ParsePeriod(q.Get("from"), q.Get("to"), time.Now())
	if err != nil {
		h.fail(w, err)
		return nil, false
	}
	if scope.AuthorID == 0 {
		if scope.TeamID, err = httpx.ParseTeamID(q.Get("team")); err != nil {
			h.fail(w, err)
			return nil, false
		}
	}
	d, err := h.App.Analyze(r.Context(), id, period, scope)
	if err != nil {
		h.fail(w, err)
		return nil, false
	}
	return d, true
}

func (h *Handler) metrics(w http.ResponseWriter, r *http.Request) {
	if d, ok := h.analyze(w, r, app.Scope{}); ok {
		httpx.JSON(w, http.StatusOK, struct {
			metrics.Snapshot
			Agents         *analysis.AgentProfile   `json:"agents,omitempty"`
			QualityProfile []analysis.QualitySignal `json:"quality_profile,omitempty"`
			Quality        *analysis.QualityScore   `json:"quality"`
		}{d.Snapshot, d.Agents, d.QualityProfile, d.Quality})
	}
}

func (h *Handler) trends(w http.ResponseWriter, r *http.Request) {
	if d, ok := h.analyze(w, r, app.Scope{}); ok {
		httpx.JSON(w, http.StatusOK, d.Trends)
	}
}

func (h *Handler) recommendations(w http.ResponseWriter, r *http.Request) {
	if d, ok := h.analyze(w, r, app.Scope{}); ok {
		httpx.JSON(w, http.StatusOK, d.Recommendations)
	}
}

func (h *Handler) contribution(w http.ResponseWriter, r *http.Request) {
	if d, ok := h.analyze(w, r, app.Scope{}); ok {
		httpx.JSON(w, http.StatusOK, d.Contribution)
	}
}

func (h *Handler) assignments(w http.ResponseWriter, r *http.Request) {
	if d, ok := h.analyze(w, r, app.Scope{}); ok {
		out := d.Suggestions
		if out == nil {
			httpx.JSON(w, http.StatusOK, []any{})
			return
		}
		httpx.JSON(w, http.StatusOK, out)
	}
}

func (h *Handler) definitions(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, metrics.Definitions)
}
