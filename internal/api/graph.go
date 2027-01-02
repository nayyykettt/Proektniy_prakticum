package api

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/gitparse"
	"teampulse/internal/httpx"
)

func (h *Handler) graph(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	q := r.URL.Query()
	p, err := app.ParsePeriod(q.Get("from"), q.Get("to"), time.Now().UTC())
	if err != nil {
		h.fail(w, err)
		return
	}
	filter := app.GraphFilter{Mode: q.Get("mode"), Search: q.Get("q"), Limit: 100}
	if s := q.Get("author"); s != "" {
		filter.Author, err = strconv.ParseInt(s, 10, 64)
		if err != nil || filter.Author <= 0 {
			h.fail(w, fmt.Errorf("%w: некорректный автор", domain.ErrInvalid))
			return
		}
	}
	if s := q.Get("limit"); s != "" {
		filter.Limit, err = strconv.Atoi(s)
		if err != nil {
			h.fail(w, fmt.Errorf("%w: некорректный лимит", domain.ErrInvalid))
			return
		}
	}
	graph, err := h.App.Graph(r.Context(), id, p, filter)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, graph)
}

func (h *Handler) graphFile(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	q := r.URL.Query()
	preview, err := h.App.GraphPreview(r.Context(), id, q.Get("sha"), q.Get("path"))
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpx.JSON(w, http.StatusOK, preview)
}

func (h *Handler) graphTree(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	q := r.URL.Query()
	w.Header().Set("Cache-Control", "private, no-store")
	if path := q.Get("path"); path != "" {
		commit, err := h.App.Snapshot(r.Context(), id)
		if err != nil {
			h.fail(w, err)
			return
		}
		if q.Get("sha") != commit.Hash.String() {
			h.fail(w, domain.ErrNotFound)
			return
		}
		httpx.JSON(w, http.StatusOK, gitparse.SnapshotPreview(commit, path))
		return
	}
	offset, limit := 0, 100
	if q.Has("offset") {
		offset, err = strconv.Atoi(q.Get("offset"))
	}
	if err == nil && q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err != nil {
		h.fail(w, domain.ErrInvalid)
		return
	}
	tree, err := h.App.RepositoryTree(r.Context(), id, q.Get("q"), offset, limit)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, tree)
}
