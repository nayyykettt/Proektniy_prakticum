package api

import (
	"net/http"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
	"teampulse/internal/telemetry"
)

// ListProjects — проекты, доступные текущему запросу.
func ListProjects(r *http.Request, a *app.App) ([]domain.Project, error) {
	if httpx.IsService(r) {
		return a.Store.ListProjects(r.Context())
	}
	return a.Store.ListUserProjects(r.Context(), httpx.User(r).ID)
}

func (h *Handler) listProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := ListProjects(r, h.App)
	if err != nil {
		h.fail(w, err)
		return
	}
	if ps == nil {
		ps = []domain.Project{}
	}
	httpx.JSON(w, http.StatusOK, ps)
}

func (h *Handler) createProject(w http.ResponseWriter, r *http.Request) {
	var in app.ProjectInput
	if err := decode(r, &in); err != nil {
		h.fail(w, err)
		return
	}
	p, err := h.App.CreateProject(r.Context(), httpx.User(r).ID, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, p)
}

func (h *Handler) getProject(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	p, err := h.App.Store.GetProject(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

func (h *Handler) updateProject(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	var in app.ProjectInput
	if err := decode(r, &in); err != nil {
		h.fail(w, err)
		return
	}
	p, err := h.App.UpdateProject(r.Context(), id, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

func (h *Handler) deleteProject(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	if err := h.App.DeleteProject(r.Context(), id); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) sync(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	if r.URL.Query().Get("wait") == "true" {
		res, err := h.App.Sync(r.Context(), id)
		if err != nil {
			h.fail(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, res)
		return
	}
	if err := h.App.SyncAsyncRequest(id, telemetry.RequestID(r.Context())); err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusAccepted, map[string]string{"status": domain.SyncRunning})
}
