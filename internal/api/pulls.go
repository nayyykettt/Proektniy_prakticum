package api

import (
	"net/http"
	"strconv"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

func (h *Handler) pulls(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	days := 30
	if s := r.URL.Query().Get("days"); s != "" {
		days, err = strconv.Atoi(s)
		if err != nil || days < 1 || days > 365 {
			h.fail(w, domain.ErrInvalid)
			return
		}
	}
	ctx := r.Context()
	w.Header().Set("Cache-Control", "private, no-store")
	switch {
	case r.Method == "POST" && r.PathValue("iid") != "":
		var iid int64
		iid, err = httpx.PathID(r, "iid")
		if err == nil {
			err = h.App.RefreshOnePull(ctx, id, int(iid))
		}
	case r.Method == "POST":
		err = h.App.RefreshPulls(ctx, id)
	case r.PathValue("iid") != "":
		var iid int64
		iid, err = httpx.PathID(r, "iid")
		var input struct {
			Before, After []string
			Publish       bool
		}
		if err == nil {
			err = decode(r, &input)
		}
		if err == nil {
			actor := httpx.User(r).Login
			if actor == "" {
				actor = "API"
			}
			err = h.App.AssignReview(ctx, id, int(iid), actor, input.Before, input.After, input.Publish)
		}
	case r.Method == "PUT":
		var c domain.ReviewConfig
		if err = decode(r, &c); err == nil {
			err = h.App.ReviewSettings(ctx, id, c)
		}
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	b, err := h.App.ReviewPeriod(ctx, id, time.Now().UTC(), days)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, b)
}
