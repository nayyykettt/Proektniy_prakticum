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

// requireProjectOwnerSession is deliberately narrower than ordinary API
// access: ingestion service tokens may read/collect source data but may not
// attest personal identities or edit the historical team roster.
func (h *Handler) requireProjectOwnerSession(w http.ResponseWriter, r *http.Request, projectID int64) bool {
	actor := httpx.User(r).ID
	if actor == 0 || httpx.IsService(r) {
		httpx.JSONError(w, http.StatusForbidden, "Требуется авторизованный владелец проекта")
		return false
	}
	p, err := h.App.Store.GetProject(r.Context(), projectID)
	if err != nil {
		h.fail(w, err)
		return false
	}
	if p.OwnerID != actor {
		h.fail(w, domain.ErrNotFound)
		return false
	}
	return true
}

func (h *Handler) mergeAuthors(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	if !h.requireProjectOwnerSession(w, r, id) {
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

func (h *Handler) verifyAuthor(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	if !h.requireProjectOwnerSession(w, r, id) {
		return
	}
	aid, err := httpx.PathID(r, "aid")
	if err != nil {
		h.fail(w, err)
		return
	}
	var in struct {
		Verified *bool `json:"verified"`
	}
	if err := decode(r, &in); err != nil {
		h.fail(w, err)
		return
	}
	if in.Verified == nil {
		h.fail(w, domain.ErrInvalid)
		return
	}
	if err := h.App.Store.SetAuthorVerified(r.Context(), id, aid, *in.Verified); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
