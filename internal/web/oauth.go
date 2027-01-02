package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"teampulse/internal/config"
	"teampulse/internal/httpx"
	"teampulse/internal/secure"
)

type oauthProvider struct {
	config.OAuthClient
	name, authorize, token, profile, scope, callback string
}

func (h *Handler) oauthProvider(w http.ResponseWriter, r *http.Request) (oauthProvider, bool) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	cfg := h.App.Cfg
	p := oauthProvider{name: r.PathValue("provider")}
	switch p.name {
	case "google":
		p.OAuthClient = cfg.Google
		p.authorize = "https://accounts.google.com/o/oauth2/v2/auth"
		p.token = "https://oauth2.googleapis.com/token"
		p.profile = "https://openidconnect.googleapis.com/v1/userinfo"
		p.scope = "openid"
	case "github":
		p.OAuthClient = cfg.GitHub
		p.authorize = "https://github.com/login/oauth/authorize"
		p.token = "https://github.com/login/oauth/access_token"
		p.profile = "https://api.github.com/user"
	default:
		http.NotFound(w, r)
		return p, false
	}
	if p.ID == "" || p.Secret == "" {
		h.renderAuth(w, r, 503, "login", "", "Этот способ входа пока не настроен. Воспользуйтесь логином и паролем.")
		return p, false
	}
	p.callback = cfg.OAuthBaseURL + "/oauth/" + p.name + "/callback"
	return p, true
}

func (p oauthProvider) cookie(value string, ttl int) *http.Cookie {
	return &http.Cookie{Name: "tp_oauth_" + p.name, Path: "/oauth/" + p.name + "/callback", Value: value, MaxAge: ttl,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(p.callback, "https://")}
}

func (h *Handler) oauthStart(w http.ResponseWriter, r *http.Request) {
	p, ok := h.oauthProvider(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	next := httpx.SafeNext(query.Get("next"))
	remember := len(query["remember"]) == 1 && query.Get("remember") == "1"
	if len(next) > 1800 {
		next = "/"
	}
	// Начинаем на том же хосте, куда вернётся браузер с cookie.
	base, _ := url.Parse(h.App.Cfg.OAuthBaseURL)
	if !strings.EqualFold(base.Host, r.Host) {
		start := url.Values{"next": {next}}
		if remember {
			start.Set("remember", "1")
		}
		http.Redirect(w, r, h.App.Cfg.OAuthBaseURL+"/oauth/"+p.name+"?"+start.Encode(), 303)
		return
	}
	state := rand.Text()
	verifier := rand.Text() + rand.Text()
	challenge := sha256.Sum256([]byte(verifier))
	flow := strings.Join([]string{p.name, state, verifier, base64.RawURLEncoding.EncodeToString([]byte(next))}, ":")
	// The user opts in at the start only. Bind this decision to the same
	// signed short-lived flow as state and PKCE; never trust callback flags.
	if remember {
		flow += ":remember"
	}
	http.SetCookie(w, p.cookie(h.Auth.Box.NewSession(flow, 10*time.Minute), 600))
	q := url.Values{"client_id": {p.ID}, "response_type": {"code"}, "redirect_uri": {p.callback}, "state": {state},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}}
	if p.scope != "" {
		q.Set("scope", p.scope)
	}
	http.Redirect(w, r, p.authorize+"?"+q.Encode(), 303)
}

// Переход с документа TeamPulse позволяет сохранить SameSite=Strict у основной сессии.
var oauthDone = template.Must(template.New("done").Parse(`<!doctype html><html lang="ru"><meta charset="utf-8"><meta http-equiv="refresh" content="0;url={{.}}"><title>Вход в TeamPulse</title><a href="{{.}}">Продолжить в TeamPulse</a></html>`))

func (h *Handler) oauthCallback(w http.ResponseWriter, r *http.Request) {
	p, ok := h.oauthProvider(w, r)
	if !ok {
		return
	}
	cookie, err := r.Cookie(p.cookie("", -1).Name)
	var parts []string
	if err == nil {
		if flow, valid := h.Auth.Box.ParseSession(cookie.Value); valid {
			parts = strings.Split(flow, ":")
		}
	}
	q := r.URL.Query()
	// A four-field flow is the regular (also pre-upgrade) login.
	remember := len(parts) == 5 && parts[4] == "remember"
	if (!remember && len(parts) != 4) || parts[0] != p.name || !secure.Equal(parts[1], q.Get("state")) {
		h.renderAuth(w, r, 400, "login", "", "Ссылка для входа недействительна или устарела. Начните вход заново.")
		return
	}
	http.SetCookie(w, p.cookie("", -1))
	dest, _ := base64.RawURLEncoding.DecodeString(parts[3])
	next := httpx.SafeNext(string(dest))
	if q.Get("error") != "" || q.Get("code") == "" {
		http.Redirect(w, r, "/login?msg=oauth_cancel&next="+url.QueryEscape(next), 303)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	subject, err := p.subject(ctx, q.Get("code"), parts[2])
	if err != nil {
		http.Redirect(w, r, "/login?msg=oauth_failed&next="+url.QueryEscape(next), 303)
		return
	}
	if err = h.Auth.LoginOAuthRemember(w, r, p.name, subject, remember); err != nil {
		h.App.Log.Error("OAuth", "provider", p.name, "err", err)
		h.renderAuth(w, r, 500, "login", "", "Не удалось открыть сессию. Повторите позже.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = oauthDone.Execute(w, next)
}

func (p oauthProvider) subject(ctx context.Context, code, verifier string) (string, error) {
	form := url.Values{"client_id": {p.ID}, "client_secret": {p.Secret}, "code": {code}, "redirect_uri": {p.callback},
		"grant_type": {"authorization_code"}, "code_verifier": {verifier}}
	req, err := http.NewRequestWithContext(ctx, "POST", p.token, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token struct {
		Access string `json:"access_token"`
	}
	if err = oauthJSON(req, &token); err != nil || token.Access == "" {
		return "", errors.New("OAuth: нет токена")
	}
	req, err = http.NewRequestWithContext(ctx, "GET", p.profile, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token.Access)
	var profile struct {
		Sub string
		ID  int64
	}
	if err = oauthJSON(req, &profile); err != nil {
		return "", err
	}
	if p.name == "google" && profile.Sub != "" {
		return profile.Sub, nil
	}
	if p.name == "github" && profile.ID > 0 {
		return strconv.FormatInt(profile.ID, 10), nil
	}
	return "", errors.New("OAuth: нет идентификатора")
}

func oauthJSON(req *http.Request, dst any) error {
	req.Header.Set("Accept", "application/json")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("OAuth: ошибка провайдера")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst)
}
