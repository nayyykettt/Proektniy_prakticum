package api

import (
	"net/http"

	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

func (h *Handler) listTeams(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	ts, err := h.App.Store.ListTeams(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	if ts == nil {
		ts = []domain.Team{}
	}
	httpx.JSON(w, http.StatusOK, ts)
}

func (h *Handler) saveTeam(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	if !h.requireProjectOwnerSession(w, r, id) {
		return
	}
	var t domain.Team
	if err := decode(r, &t); err != nil {
		h.fail(w, err)
		return
	}
	t.ProjectID = id
	if err := h.App.Store.SaveTeam(r.Context(), &t); err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, t)
}

func (h *Handler) deleteTeam(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	if !h.requireProjectOwnerSession(w, r, id) {
		return
	}
	tid, err := httpx.PathID(r, "tid")
	if err != nil {
		h.fail(w, err)
		return
	}
	if err := h.App.Store.DeleteTeam(r.Context(), id, tid); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
