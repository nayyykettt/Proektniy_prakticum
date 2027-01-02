// Package api — REST API сервиса (JSON).
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

// Handler — обработчики API.
type Handler struct {
	App  *app.App
	Auth *httpx.Auth
}

// Register подключает маршруты API к mux.
func (h *Handler) Register(mux *http.ServeMux) {
	// Каждый маршрут с {id} или {rid} проверяет, что проект принадлежит пользователю.
	route := func(pattern string, fn http.HandlerFunc) {
		mux.Handle(pattern, h.Auth.API(h.owned(fn)))
	}
	route("GET /api/offline", h.browserOnly(h.offlineSession))
	route("GET /api/projects/{id}/offline", h.browserOnly(h.offline))
	route("PUT /api/projects/{id}/offline/{iid}", h.browserOnly(h.offlineReview))
	route("GET /api/projects", h.listProjects)
	route("POST /api/projects", h.createProject)
	route("GET /api/projects/{id}", h.getProject)
	route("PUT /api/projects/{id}", h.updateProject)
	route("DELETE /api/projects/{id}", h.deleteProject)
	route("POST /api/projects/{id}/sync", h.sync)

	mux.Handle("POST /api/projects/{id}/reviews", h.Auth.API(http.HandlerFunc(h.flow)))
	mux.HandleFunc("POST /hooks/github/{id}", h.githubHook)
	route("GET /api/projects/{id}/pulls", h.pulls)
	route("POST /api/projects/{id}/pulls/sync", h.pulls)
	route("POST /api/projects/{id}/pulls/{iid}/sync", h.pulls)
	route("PUT /api/projects/{id}/pulls/settings", h.pulls)
	route("PUT /api/projects/{id}/pulls/{iid}/reviewers", h.pulls)
	route("GET /api/projects/{id}/graph", h.graph)
	route("GET /api/projects/{id}/graph/file", h.graphFile)
	route("GET /api/projects/{id}/graph/tree", h.graphTree)
	route("GET /api/projects/{id}/board", h.board)
	route("GET /api/projects/{id}/delivery", h.delivery)
	route("PUT /api/projects/{id}/delivery/{kind}", h.recordDelivery)
	route("GET /api/projects/{id}/metrics", h.metrics)
	route("GET /api/projects/{id}/trends", h.trends)
	route("GET /api/projects/{id}/recommendations", h.recommendations)
	route("GET /api/projects/{id}/contribution", h.contribution)
	route("GET /api/projects/{id}/assignments", h.assignments)

	route("GET /api/projects/{id}/authors", h.listAuthors)
	route("GET /api/projects/{id}/authors/{aid}", h.author)
	route("POST /api/projects/{id}/authors/merge", h.mergeAuthors)
	route("PUT /api/projects/{id}/authors/{aid}/verification", h.verifyAuthor)

	route("GET /api/projects/{id}/teams", h.listTeams)
	route("POST /api/projects/{id}/teams", h.saveTeam)
	route("DELETE /api/projects/{id}/teams/{tid}", h.deleteTeam)

	route("GET /api/projects/{id}/reports", h.listReports)
	route("POST /api/projects/{id}/reports", h.createReport)
	route("GET /api/reports/{rid}", h.getReport)

	route("GET /api/metrics/definitions", h.definitions)
}

func (h *Handler) owned(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := httpx.CheckAccess(r, h.App); err != nil {
			h.fail(w, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) fail(w http.ResponseWriter, err error) { httpx.Fail(w, h.App.Log, err) }

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		err = dec.Decode(new(json.RawMessage))
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return err
	}
	return fmt.Errorf("%w: ожидается один JSON-документ с известными полями", domain.ErrInvalid)
}
