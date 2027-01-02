package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/config"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
	"teampulse/internal/secure"
	"teampulse/internal/storage"
)

func TestAccountDeletionHTTP(t *testing.T) {
	db, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := secure.NewBox([]byte("fixture secret for account deletion"))
	if err != nil {
		t.Fatal(err)
	}
	auth := &httpx.Auth{Users: db, Box: box}
	h, err := New(&app.App{Cfg: &config.Config{}, Store: db, Box: box, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}, auth)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.Register(mux)
	request := func(method, path, session string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if session != "" {
			r.AddCookie(&http.Cookie{Name: "tp_session", Value: session})
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	hash, err := secure.HashPassword("fixture-secret-123")
	if err != nil {
		t.Fatal(err)
	}
	user, err := db.CreateUser(t.Context(), "fixture", hash)
	if err != nil {
		t.Fatal(err)
	}
	sessionFor := func(uid int64, ttl time.Duration) string {
		t.Helper()
		raw := box.NewSession(strconv.FormatInt(uid, 10), ttl)
		_, exp, ok := box.SessionDetails(raw)
		if !ok {
			t.Fatal("fixture session invalid")
		}
		if err := db.CreateSession(t.Context(), uid, httpx.SessionHash(raw), exp); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	session := sessionFor(user.ID, 12*time.Hour)
	secondSession := sessionFor(user.ID, 12*time.Hour)
	form := url.Values{"csrf": {box.CSRFToken(session)}, "confirm": {user.Login}, "password": {"fixture-secret-123"}, "user_id": {"999"}}
	if w := request("GET", "/account", session, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Удаление аккаунта") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		name    string
		session string
		mutate  func(url.Values)
		code    int
	}{
		{"anonymous", "", nil, 303}, {"wrong csrf", session, func(v url.Values) { v.Set("csrf", "broken") }, 403},
		{"wrong login", session, func(v url.Values) { v.Set("confirm", "other") }, 400},
		{"wrong password", session, func(v url.Values) { v.Set("password", "invalid") }, 403},
	} {
		copy, _ := url.ParseQuery(form.Encode())
		if tc.mutate != nil {
			tc.mutate(copy)
		}
		w := request("POST", "/account/delete", tc.session, copy)
		if w.Code != tc.code || w.Header().Get("Clear-Site-Data") != "" {
			t.Fatal(tc.name, w.Code, w.Header())
		}
	}
	p := &domain.Project{OwnerID: user.ID, Name: "owned", RepoURL: "x"}
	if err = db.CreateProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if w := request("POST", "/account/delete", session, form); w.Code != 409 {
		t.Fatal("cascade blocked", w.Code)
	}
	if err = db.DeleteProject(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}
	w := request("POST", "/account/delete", session, form)
	if w.Code != 303 || w.Header().Get("Location") != "/login?msg=account_deleted" || !strings.Contains(w.Header().Get("Clear-Site-Data"), "storage") {
		t.Fatal(w.Code, w.Header())
	}
	for _, name := range []string{"tp_session", "tp_view"} {
		valid := false
		for _, cookie := range w.Result().Cookies() {
			if cookie.Name == name && cookie.MaxAge < 0 {
				valid = true
			}
		}
		if !valid {
			t.Fatal("cookie not removed", name)
		}
	}
	newUser, err := db.CreateUser(t.Context(), "fixture", hash)
	if err != nil || newUser.ID <= user.ID {
		t.Fatal("reused id", err)
	}
	if w = request("GET", "/account", session, nil); w.Code != 303 || !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Fatal("old signed session accepted", w.Code)
	}
	if w = request("GET", "/account", secondSession, nil); w.Code != 303 {
		t.Fatal("second session not revoked", w.Code)
	}
	oauth, err := db.OAuthUser(t.Context(), "google", "subject")
	if err != nil {
		t.Fatal(err)
	}
	stale := sessionFor(oauth.ID, 11*time.Hour)
	if w = request("POST", "/account/delete", stale, url.Values{"csrf": {box.CSRFToken(stale)}, "confirm": {oauth.Login}}); w.Code != 403 {
		t.Fatal("stale oauth session accepted", w.Code)
	}
	fresh := sessionFor(oauth.ID, 12*time.Hour)
	if w = request("POST", "/account/delete", fresh, url.Values{"csrf": {box.CSRFToken(fresh)}, "confirm": {oauth.Login}}); w.Code != 303 {
		t.Fatal("recent oauth session failed", w.Code)
	}
}
