package web

import (
	"net/http"

	"teampulse/internal/httpx"
)

func (h *Handler) graph(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	f, _, err := parseFilter(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	b := h.base(r, "Граф PR — "+p.Name)
	b.Project, b.Tab = p, "graph"
	b.Links = f.projectLinks(p.ID)
	h.render(w, r, http.StatusOK, "graph.html", struct {
		Base
		Filter Filter
	}{b, f})
}

func (h *Handler) reviewPage(w http.ResponseWriter, r *http.Request) {
	id, e := httpx.PathID(r, "id")
	if e != nil {
		h.fail(w, r, e)
		return
	}
	p, e := h.App.Store.GetProject(r.Context(), id)
	if e != nil || !h.App.ReviewAccess(r.Context(), id, httpx.User(r).Login, httpx.CanAccess(r, p)) {
		http.NotFound(w, r)
		return
	}
	b := h.base(r, "Code Review — "+p.Name)
	h.render(w, r, 200, "reviews.html", struct {
		Base
		ID int64
	}{b, id})
}
