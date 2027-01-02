package web

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"teampulse/internal/app"
	"teampulse/internal/config"
	"teampulse/internal/httpx"
	"teampulse/internal/secure"
	"teampulse/internal/storage"
)

type oauthTransport func(*http.Request) (*http.Response, error)

func (f oauthTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOAuth(t *testing.T) {
	db, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, _ := secure.NewBox([]byte("test-secret-for-oauth"))
	cfg := &config.Config{OAuthBaseURL: "http://localhost:8080"}
	h, err := New(&app.App{Cfg: cfg, Store: db, Box: box}, &httpx.Auth{Users: db, Box: box})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.Register(mux)
	get := func(path string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", cfg.OAuthBaseURL+path, nil)
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	for _, page := range []string{"/login", "/register"} {
		body := get(page, nil).Body.String()
		for _, name := range []string{"google", "github"} {
			if !strings.Contains(body, "/oauth/"+name+"?next=") {
				t.Fatal(page, name)
			}
		}
	}
	if w := get("/oauth/google", nil); w.Code != 503 {
		t.Fatal(w.Code)
	}
	cfg.Google = config.OAuthClient{ID: "id", Secret: "secret"}
	cfg.GitHub = cfg.Google
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	ids := map[string]int64{}
	for _, tc := range []struct {
		name     string
		choice   []string
		remember bool
	}{
		{"google", nil, false}, {"github", nil, false},
		{"google", []string{"1"}, true}, {"github", []string{"1"}, true},
		{"github", []string{"true"}, false}, {"google", []string{"0"}, false},
		{"google", []string{"1", "0"}, false}, {"github", []string{"1", "1"}, false},
	} {
		name := tc.name
		path := "/oauth/" + name
		startQuery := url.Values{"next": {"/projects?tab=mine"}}
		startQuery["remember"] = tc.choice
		startPath := path + "?" + startQuery.Encode()
		// Production aliases redirect before the short-lived cookie is set.
		aliasReq := httptest.NewRequest("GET", "https://alias.invalid"+startPath, nil)
		aliasResp := httptest.NewRecorder()
		mux.ServeHTTP(aliasResp, aliasReq)
		canonical, err := aliasResp.Result().Location()
		if err != nil || aliasResp.Code != http.StatusSeeOther || canonical.Host != "localhost:8080" ||
			canonical.Path != path || (canonical.Query().Get("remember") == "1") != tc.remember ||
			canonical.Query().Get("next") != "/projects?tab=mine" || len(aliasResp.Result().Cookies()) != 0 {
			t.Fatalf("unexpected canonical start for %s choice %q", name, tc.choice)
		}
		start := get(canonical.RequestURI(), nil).Result()
		loc, err := start.Location()
		if err != nil {
			t.Fatal(err)
		}
		q := loc.Query()
		callback := path + "/callback"
		if q.Get("redirect_uri") != cfg.OAuthBaseURL+callback || q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || q.Has("client_secret") || q.Has("remember") {
			t.Fatal(loc)
		}
		cookie := start.Cookies()[0]
		if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
			t.Fatal(cookie)
		}
		calls := 0
		http.DefaultTransport = oauthTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			body := `{"access_token":"example"}`
			switch r.URL.Host + r.URL.Path {
			case "oauth2.googleapis.com/token", "github.com/login/oauth/access_token":
				sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
				if base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") || r.FormValue("code") != "good" || r.FormValue("client_secret") != "secret" {
					t.Fatal("token exchange")
				}
			case "openidconnect.googleapis.com/v1/userinfo", "api.github.com/user":
				if r.Header.Get("Authorization") != "Bearer example" {
					t.Fatal("missing bearer")
				}
				body = `{"sub":"42","id":42}`
			default:
				t.Fatal(r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		if w := get(callback+"?state=bad&code=good", cookie); w.Code != 400 || calls != 0 {
			t.Fatal(w.Code)
		}
		cb := callback + "?state=" + q.Get("state")
		if w := get(cb+"&error=access_denied", cookie); w.Code != 303 || calls != 0 {
			t.Fatal(w.Code)
		}
		forged := *cookie
		forged.Value = "modified" + cookie.Value
		if w := get(cb+"&remember=1&code=good", &forged); w.Code != 400 || calls != 0 {
			t.Fatal("modified flow accepted")
		}
		// An arbitrary callback preference must not override the signed start.
		callbackChoice := "1"
		if tc.remember {
			callbackChoice = "0"
		}
		w := get(cb+"&code=good&remember="+callbackChoice, cookie)
		if w.Code != 200 || calls != 2 || !strings.Contains(w.Body.String(), "/projects?tab=mine") {
			t.Fatal(w.Code, w.Body.String())
		}
		var id int64
		for _, c := range w.Result().Cookies() {
			if c.Name == "tp_session" {
				// Check the real authenticated identity, not the internal
				// serialized representation of a normal or remembered ticket.
				identityReq := httptest.NewRequest("GET", "/projects", nil)
				identityReq.AddCookie(c)
				h.Auth.Web(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					id = httpx.User(r).ID
				})).ServeHTTP(httptest.NewRecorder(), identityReq)
				wantAge := 0
				if tc.remember {
					wantAge = 30 * 24 * 60 * 60
				}
				if c.MaxAge != wantAge {
					t.Fatalf("%s choice %q session MaxAge = %d; want %d", name, tc.choice, c.MaxAge, wantAge)
				}
				// Provider callback must issue a persisted authenticated session.
				if logged := get("/projects", c); logged.Code == http.StatusSeeOther {
					t.Fatal("OAuth session not accepted")
				}
			}
		}
		if id == 0 || (ids[name] != 0 && ids[name] != id) {
			t.Fatal("unexpected session", id)
		}
		ids[name] = id
	}
	if ids["google"] == ids["github"] {
		t.Fatal("providers merged")
	}
}
