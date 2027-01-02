package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"teampulse/internal/app"
	"teampulse/internal/config"
	"teampulse/internal/httpx"
	"teampulse/internal/secure"
	"teampulse/internal/storage"
)

// Exercise the same URL-encoded form and HTML the browser uses, not just
// Auth.LoginRemember: URL parameters cannot substitute for checkbox consent.
func TestPasswordLoginRememberForm(t *testing.T) {
	db, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := secure.NewBox([]byte("test fixture for remember form"))
	if err != nil {
		t.Fatal(err)
	}
	auth := &httpx.Auth{Users: db, Box: box, SecureCookie: true}
	h, err := New(&app.App{Cfg: &config.Config{}, Store: db, Box: box}, auth)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.Register(mux)
	const password = "fixture-password-123"
	hash, err := secure.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateUser(t.Context(), "fixture", hash); err != nil {
		t.Fatal(err)
	}
	req := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://localhost"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		name, path string
		values     []string
		wantMaxAge int
	}{
		{"checked", "/login", []string{"1"}, 30 * 24 * 60 * 60},
		{"unchecked", "/login", nil, 0},
		{"query not consent", "/login?remember=1", nil, 0},
		{"other value", "/login", []string{"on"}, 0},
		{"ambiguous field", "/login", []string{"1", "0"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := url.Values{"login": {"fixture"}, "password": {password}, "next": {"/account"}}
			if tc.values != nil {
				v["remember"] = tc.values
			}
			w := req(http.MethodPost, tc.path, v)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account" {
				t.Fatalf("unexpected response: %d %q", w.Code, w.Header().Get("Location"))
			}
			for _, name := range []string{"tp_session", "tp_view"} {
				found := false
				for _, c := range w.Result().Cookies() {
					if c.Name == name {
						found = true
						if c.Value == "" || c.MaxAge != tc.wantMaxAge || (tc.wantMaxAge == 0 && !c.Expires.IsZero()) {
							t.Errorf("wrong lifetime for %s: max-age=%d expires=%v", name, c.MaxAge, c.Expires)
						}
					}
				}
				if !found {
					t.Errorf("missing %s", name)
				}
			}
		})
	}
	input := regexp.MustCompile(`(?i)<input\b[^>]*\bname="remember"[^>]*>`)
	checked := regexp.MustCompile(`(?i)\schecked(?:\s|=|/?>)`)
	for _, tc := range []struct {
		name, method, path string
		v                  url.Values
		code               int
		want               bool
	}{
		{"no opt-in from URL", "GET", "/login?remember=1", nil, 200, false},
		{"checked on retry", "POST", "/login", url.Values{"login": {"fixture"}, "password": {"incorrect-example"}, "remember": {"1"}}, 401, true},
		{"unchecked on retry", "POST", "/login?remember=1", url.Values{"login": {"fixture"}, "password": {"incorrect-example"}}, 401, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := req(tc.method, tc.path, tc.v)
			field := input.FindString(w.Body.String())
			if w.Code != tc.code || field == "" || checked.MatchString(field) != tc.want {
				t.Errorf("status=%d, checkbox=%q", w.Code, field)
			}
			for _, c := range w.Result().Cookies() {
				if c.Name == "tp_session" {
					t.Error("issued auth cookie without successful login")
				}
			}
			if strings.Contains(w.Body.String(), "incorrect-example") {
				t.Error("repopulated password")
			}
		})
	}
}
