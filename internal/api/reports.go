package api

import (
	"net/http"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

func (h *Handler) listReports(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	rs, err := h.App.Store.ListReports(r.Context(), id, 100)
	if err != nil {
		h.fail(w, err)
		return
	}
	if rs == nil {
		rs = []domain.StoredReport{}
	}
	httpx.JSON(w, http.StatusOK, rs)
}

func (h *Handler) createReport(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	var in struct {
		From   string `json:"from"`
		To     string `json:"to"`
		TeamID int64  `json:"team_id"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, err)
		return
	}
	period, err := app.ParsePeriod(in.From, in.To, time.Now())
	if err != nil {
		h.fail(w, err)
		return
	}
	rep, err := h.App.GenerateReport(r.Context(), id, period, in.TeamID, "manual")
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, rep)
}

func (h *Handler) getReport(w http.ResponseWriter, r *http.Request) {
	if err := httpx.ServeReport(w, r, h.App, "json"); err != nil {
		h.fail(w, err)
	}
}
