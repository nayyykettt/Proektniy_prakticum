package api

import (
	"net/http"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

func (h *Handler) listAuthors(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	if _, err := h.App.Store.GetProject(r.Context(), id); err != nil {
		h.fail(w, err)
		return
	}
	as, err := h.App.Store.ListAuthors(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	if as == nil {
		as = []domain.Author{}
	}
	httpx.JSON(w, http.StatusOK, as)
}

func (h *Handler) author(w http.ResponseWriter, r *http.Request) {
	aid, err := httpx.PathID(r, "aid")
	if err != nil {
		h.fail(w, err)
		return
	}
	if d, ok := h.analyze(w, r, app.Scope{AuthorID: aid}); ok {
		httpx.JSON(w, http.StatusOK, d)
	}
}

func (h *Handler) mergeAuthors(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	var in struct {
		TargetID int64 `json:"target_id"`
		SourceID int64 `json:"source_id"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, err)
		return
	}
	if err := h.App.Store.MergeAuthors(r.Context(), id, in.TargetID, in.SourceID); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
