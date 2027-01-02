package api

import (
	"net/http"
	"os"
	"regexp"
	"strings"

	"teampulse/internal/httpx"
)

func (h *Handler) browserOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		scope, _ := h.Auth.OfflineSession(r)
		if scope == "" || strings.EqualFold(os.Getenv("TEAMPULSE_DISABLE_OFFLINE"), "true") {
			httpx.JSONError(w, 403, "автономный доступ запрещён")
			return
		}
		w.Header().Set("X-TeamPulse-View", scope)
		next(w, r)
	}
}

func (h *Handler) offlineSession(w http.ResponseWriter, r *http.Request) {
	ps, err := ListProjects(r, h.App)
	if err != nil {
		h.fail(w, err)
		return
	}
	type item struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	list := make([]item, 0, len(ps))
	for _, p := range ps {
		list = append(list, item{p.ID, p.Name})
	}
	scope, exp := h.Auth.OfflineSession(r)
	httpx.JSON(w, 200, map[string]any{"user": httpx.User(r).ID, "scope": scope, "expires": exp * 1000, "projects": list, "csrf": h.Auth.CSRFToken(r)})
}

var operationID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (h *Handler) offlineReview(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	iid, err := httpx.PathID(r, "iid")
	if err != nil {
		h.fail(w, err)
		return
	}
	var op struct {
		Operation, Head string
		Before, After   []string
	}
	if err = decode(r, &op); err != nil {
		h.fail(w, err)
		return
	}
	if !operationID.MatchString(op.Operation) {
		httpx.JSONError(w, 400, "некорректный идентификатор операции")
		return
	}
	err = h.App.OfflineReview(r.Context(), id, int(iid), httpx.User(r).Login, op.Before, op.After, op.Operation, op.Head)
	if err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
