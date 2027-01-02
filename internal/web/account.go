package web

import (
	"errors"
	"net/http"

	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

type accountView struct {
	Base
	UsesPassword bool
	Projects     int
}

func (h *Handler) showAccount(w http.ResponseWriter, r *http.Request, status int, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	uses, err := h.Auth.AccountUsesPassword(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	projects, err := h.App.Store.ListUserProjects(r.Context(), httpx.User(r).ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v := accountView{Base: h.base(r, "Настройки аккаунта"), UsesPassword: uses, Projects: len(projects)}
	v.Error = msg
	h.render(w, r, status, "account.html", v)
}

func (h *Handler) account(w http.ResponseWriter, r *http.Request) {
	h.showAccount(w, r, http.StatusOK, "")
}

func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := httpx.User(r)
	if u.ID == 0 || httpx.IsService(r) {
		http.Error(w, "Требуется вход", http.StatusUnauthorized)
		return
	}
	if r.PostForm.Get("confirm") != u.Login {
		h.showAccount(w, r, 400, "Введите точный логин для подтверждения.")
		return
	}
	if err := h.Auth.ConfirmAccountDeletion(r, r.PostForm.Get("password")); err != nil {
		switch {
		case errors.Is(err, httpx.ErrBadCredentials):
			h.showAccount(w, r, 403, "Неверный пароль.")
		case errors.Is(err, httpx.ErrRecentOAuthRequired):
			h.showAccount(w, r, 403, "Выйдите и повторно войдите через Google или GitHub; затем подтвердите удаление в течение пяти минут.")
		case errors.Is(err, httpx.ErrTooManyAttempts):
			h.showAccount(w, r, 429, "Слишком много попыток. Повторите через 15 минут.")
		default:
			h.fail(w, r, err)
		}
		return
	}
	if err := h.App.Store.DeleteEmptyAccount(r.Context(), u.ID); err != nil {
		if errors.Is(err, domain.ErrSyncActive) {
			h.showAccount(w, r, 409, "Идёт обработка связанных ревью. Повторите через несколько минут.")
			return
		}
		if errors.Is(err, domain.ErrConflict) {
			h.showAccount(w, r, 409, "У аккаунта есть проекты. Удалите каждый проект отдельно, прежде чем удалять аккаунт.")
			return
		}
		h.fail(w, r, err)
		return
	}
	h.Auth.ClearSessionCookies(w)
	// Only after deletion succeeded. Never clear offline edits on a rejected request.
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	http.Redirect(w, r, "/login?msg=account_deleted", 303)
}
