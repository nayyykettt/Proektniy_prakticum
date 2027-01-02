package web

import (
	"errors"
	"net/http"
	"strings"

	"teampulse/internal/httpx"
)

// authView — форма входа или регистрации.
type authView struct {
	Base
	Mode     string // login | register
	Next     string
	Login    string
	Remember bool
	Rules    struct{ MinLogin, MaxLogin, MinPassword, MaxPassword int }
}

func (h *Handler) renderAuth(w http.ResponseWriter, r *http.Request, status int, mode, login, errMsg string) {
	title := "Вход"
	if mode == "register" {
		title = "Регистрация"
	}
	v := authView{Base: Base{Title: title, Error: errMsg, Flash: flashes[r.URL.Query().Get("msg")]}, Mode: mode,
		Next: httpx.SafeNext(r.FormValue("next")), Login: login, Remember: mode == "login" && rememberPasswordLogin(r)}
	v.Rules.MinLogin, v.Rules.MaxLogin = httpx.MinLoginLen, httpx.MaxLoginLen
	v.Rules.MinPassword, v.Rules.MaxPassword = httpx.MinPasswordLen, httpx.MaxPasswordLen
	h.render(w, r, status, "login.html", v)
}

func (h *Handler) loginPage(w http.ResponseWriter, r *http.Request) {
	if h.Auth.LoggedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	var msg string
	switch r.URL.Query().Get("msg") {
	case "oauth_failed":
		msg = "Провайдер не подтвердил вход. Попробуйте ещё раз."
	case "oauth_cancel":
		msg = "Вход отменён. Выберите способ входа."
	}
	h.renderAuth(w, r, http.StatusOK, "login", r.URL.Query().Get("login"), msg)
}

// rememberPasswordLogin requires an explicit, unambiguous opt-in in the POST
// body. A bookmarked/query URL must never select persistence for the user.
func rememberPasswordLogin(r *http.Request) bool {
	values := r.PostForm["remember"]
	return r.Method == http.MethodPost && len(values) == 1 && values[0] == "1"
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpx.WriteFormError(w, err)
		return
	}
	login := strings.TrimSpace(r.PostFormValue("login"))
	_, err := h.Auth.LoginRemember(w, r, login, r.PostFormValue("password"), rememberPasswordLogin(r))
	switch {
	case err == nil:
		http.Redirect(w, r, httpx.SafeNext(r.PostFormValue("next")), http.StatusSeeOther)
	case errors.Is(err, httpx.ErrTooManyAttempts):
		h.renderAuth(w, r, http.StatusTooManyRequests, "login", login, "Слишком много попыток. Повторите через 15 минут.")
	case errors.Is(err, httpx.ErrBadCredentials):
		h.renderAuth(w, r, http.StatusUnauthorized, "login", login, "Неверный логин или пароль.")
	default:
		h.App.Log.Error("вход", "err", err)
		h.renderAuth(w, r, http.StatusInternalServerError, "login", login, "Внутренняя ошибка сервера. Повторите позже.")
	}
}

func (h *Handler) registerPage(w http.ResponseWriter, r *http.Request) {
	if h.Auth.LoggedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	h.renderAuth(w, r, http.StatusOK, "register", "", "")
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpx.WriteFormError(w, err)
		return
	}
	login := strings.TrimSpace(r.PostFormValue("login"))
	u, err := h.Auth.Register(w, r, login, r.PostFormValue("password"), r.PostFormValue("password_confirm"))
	if err != nil {
		status, msg := httpx.StatusOf(err)
		if errors.Is(err, httpx.ErrTooManyAttempts) {
			status, msg = http.StatusTooManyRequests, "Слишком много попыток. Повторите через 15 минут."
		}
		if status >= 500 {
			h.App.Log.Error("регистрация", "err", err)
		}
		h.renderAuth(w, r, status, "register", login, msg)
		return
	}
	h.App.Log.Info("зарегистрирован пользователь", "user", u.ID, "login", u.Login)
	redirect(w, r, httpx.SafeNext(r.PostFormValue("next")), "registered")
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.Auth.Logout(w, r); err != nil {
		h.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
