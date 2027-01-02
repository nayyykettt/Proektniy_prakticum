// End-to-end coverage for persisted sign-in against the real router and SQLite.
package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"teampulse/internal/httpx"
)

func TestRememberSessionLifecycle(t *testing.T) {
	e := newEnv(t)
	const login, pw = "remember-owner", "remember-password"
	e.signup(t, login, pw)
	auth := NewAuth(e.app)
	auth.SecureCookie = true
	h, err := New(e.app, auth)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := e.app.Store.UserByLogin(t.Context(), login)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://example.test"+path, strings.NewReader(form.Encode()))
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	loginSession := func(t *testing.T, remember bool) []*http.Cookie {
		t.Helper()
		form := url.Values{"login": {login}, "password": {pw}}
		ttl := 12 * time.Hour
		if remember {
			form.Set("remember", "1")
			ttl = 30 * 24 * time.Hour
		}
		start := time.Now()
		w := request("POST", "/login", form)
		end := time.Now()
		if w.Code != http.StatusSeeOther {
			t.Fatalf("login status %d", w.Code)
		}
		cookies := w.Result().Cookies()
		got := map[string]bool{}
		for _, c := range cookies {
			if c.Name != "tp_session" && c.Name != "tp_view" {
				continue
			}
			if got[c.Name] {
				t.Fatalf("duplicate cookie %s", c.Name)
			}
			got[c.Name] = true
			if c.Value == "" || !c.Secure || c.Path != "/" || c.Domain != "" || c.SameSite != http.SameSiteStrictMode || c.HttpOnly != (c.Name == "tp_session") {
				t.Errorf("%s: wrong cookie attributes", c.Name)
			}
			if remember {
				if c.MaxAge != int(ttl/time.Second) {
					t.Errorf("%s MaxAge=%d", c.Name, c.MaxAge)
				}
				if !c.Expires.IsZero() && (c.Expires.Unix() < start.Add(ttl).Unix() || c.Expires.Unix() > end.Add(ttl).Unix()) {
					t.Errorf("%s incorrect Expires", c.Name)
				}
			} else if c.MaxAge != 0 || !c.Expires.IsZero() {
				t.Errorf("%s persisted without opt-in", c.Name)
			}
			if c.Name == "tp_session" {
				_, exp, ok := e.app.Box.SessionDetails(c.Value)
				if !ok || exp < start.Add(ttl).Unix() || exp > end.Add(ttl).Unix() {
					t.Fatalf("wrong signed TTL for remember=%v", remember)
				}
				for _, v := range []struct {
					at     int64
					active bool
				}{{exp - 1, true}, {exp, false}} {
					active, err := e.app.Store.SessionActive(t.Context(), owner.ID, httpx.SessionHash(c.Value), v.at)
					if err != nil || active != v.active {
						t.Fatalf("wrong stored TTL at expiry offset %d: %t, %v", v.at-exp, active, err)
					}
				}
			}
		}
		if !got["tp_session"] || !got["tp_view"] {
			t.Fatal("missing session or view cookie")
		}
		return cookies
	}
	csrf := func(t *testing.T, cookies []*http.Cookie) string {
		t.Helper()
		w := request("GET", "/account", nil, cookies...)
		m := csrfRe.FindStringSubmatch(w.Body.String())
		if w.Code != 200 || len(m) != 2 {
			t.Fatalf("account page/CSRF unavailable: %d", w.Code)
		}
		return m[1]
	}
	checkAPI := func(t *testing.T, cookies []*http.Cookie, want int) {
		t.Helper()
		if got := request("GET", "/api/projects", nil, cookies...).Code; got != want {
			t.Fatalf("API %d, want %d", got, want)
		}
	}
	t.Run("invalid password", func(t *testing.T) {
		w := request("POST", "/login", url.Values{"login": {login}, "password": {"incorrect"}, "remember": {"1"}})
		if w.Code != 401 {
			t.Fatalf("invalid login: %d", w.Code)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == "tp_session" || c.Name == "tp_view" {
				t.Fatalf("failed login issued %s", c.Name)
			}
		}
		checkAPI(t, w.Result().Cookies(), 401)
	})
	t.Run("cookie lifetimes and revocation", func(t *testing.T) {
		session := loginSession(t, false)
		first := loginSession(t, true)
		second := loginSession(t, true)
		for _, cookies := range [][]*http.Cookie{session, first, second} {
			checkAPI(t, cookies, 200)
		}
		w := request("POST", "/logout", url.Values{"csrf": {csrf(t, first)}}, first...)
		if w.Code != 303 {
			t.Fatalf("logout: %d", w.Code)
		}
		cleared := map[string]bool{}
		for _, c := range w.Result().Cookies() {
			if c.MaxAge < 0 {
				cleared[c.Name] = true
			}
		}
		if !cleared["tp_session"] || !cleared["tp_view"] {
			t.Error("logout did not clear both cookies")
		}
		checkAPI(t, first, 401)
		checkAPI(t, second, 200)
		w = request("POST", "/account/delete", url.Values{"csrf": {csrf(t, second)}, "confirm": {login}, "password": {pw}}, second...)
		if w.Code != 303 {
			t.Fatalf("account deletion: %d", w.Code)
		}
		checkAPI(t, session, 401)
		checkAPI(t, second, 401)
	})
}
