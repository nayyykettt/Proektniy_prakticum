package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"

	"teampulse/internal/app"
	"teampulse/internal/httpx"
)

func (h *Handler) flow(w http.ResponseWriter, r *http.Request) {
	id, e := httpx.PathID(r, "id")
	if e != nil {
		h.fail(w, e)
		return
	}
	p, e := h.App.Store.GetProject(r.Context(), id)
	if e != nil {
		h.fail(w, e)
		return
	}
	var q app.FlowRequest
	if e = decode(r, &q); e != nil {
		h.fail(w, e)
		return
	}
	if q.Action == "sync" && httpx.CanAccess(r, p) {
		if q.IID > 0 {
			e = h.App.RefreshOnePull(r.Context(), id, q.IID)
		} else {
			e = h.App.RefreshPulls(r.Context(), id)
		}
		if e != nil {
			h.fail(w, e)
			return
		}
		httpx.JSON(w, 200, struct{}{})
		return
	}
	b, e := h.App.ReviewFlowForUser(r.Context(), p, httpx.User(r), httpx.CanAccess(r, p), q)
	if e != nil {
		h.fail(w, e)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpx.JSON(w, 200, b)
}
func (h *Handler) githubHook(w http.ResponseWriter, r *http.Request) {
	secret := os.Getenv("GITHUB_WEBHOOK_SECRET")
	body, e := io.ReadAll(r.Body)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	if secret == "" || e != nil || !hmac.Equal([]byte(r.Header.Get("X-Hub-Signature-256")), []byte("sha256="+hex.EncodeToString(mac.Sum(nil)))) {
		w.WriteHeader(403)
		return
	}
	if r.Header.Get("X-GitHub-Event") == "ping" {
		w.WriteHeader(204)
		return
	}
	var v struct {
		Repository   struct{ Full_name string }
		Pull_request struct{ Number int }
	}
	id, e := httpx.PathID(r, "id")
	delivery := r.Header.Get("X-GitHub-Delivery")
	if e != nil || delivery == "" || len(delivery) > 128 || json.Unmarshal(body, &v) != nil || v.Pull_request.Number < 1 {
		w.WriteHeader(400)
		return
	}
	p, e := h.App.Store.GetProject(r.Context(), id)
	if e != nil || !strings.EqualFold(strings.TrimSuffix(strings.TrimSuffix(p.RepoURL, "/"), ".git"), "https://github.com/"+v.Repository.Full_name) {
		w.WriteHeader(404)
		return
	}
	if e = h.App.Store.Hook(r.Context(), id, delivery, v.Pull_request.Number); e != nil {
		h.fail(w, e)
		return
	}
	w.WriteHeader(202)
}
