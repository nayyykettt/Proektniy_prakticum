package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSessionRevocationAndLoginCSRF(t *testing.T) {
	e := newEnv(t)
	u := e.signup(t, "session-owner", "password-1")
	base, _ := url.Parse(e.srv.URL)
	stolen := e.newUser(t)
	stolen.c.Jar.SetCookies(base, u.c.Jar.Cookies(base))
	if resp, _ := stolen.get("/api/projects"); resp.StatusCode != 200 {
		t.Fatalf("copied session before logout: %d", resp.StatusCode)
	}
	independent := e.newUser(t)
	if resp, _ := independent.post("/login", url.Values{"login": {"session-owner"}, "password": {"password-1"}}); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	if resp, _ := u.post("/logout", url.Values{}); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	if resp, _ := stolen.get("/api/projects"); resp.StatusCode != 401 {
		t.Fatalf("copied cookie after logout: %d", resp.StatusCode)
	}
	if resp, _ := independent.get("/api/projects"); resp.StatusCode != 200 {
		t.Fatalf("logout revoked wrong session: %d", resp.StatusCode)
	}
	account, _, err := e.app.Store.UserByLogin(t.Context(), "session-owner")
	if err != nil {
		t.Fatal(err)
	}
	legacy := e.newUser(t)
	legacy.c.Jar.SetCookies(base, []*http.Cookie{{Name: "tp_session", Value: e.app.Box.NewSession(fmt.Sprint(account.ID), 12*time.Hour), Path: "/"}})
	if resp, _ := legacy.get("/api/projects"); resp.StatusCode != 401 {
		t.Fatalf("legacy cookie accepted: %d", resp.StatusCode)
	}
	for _, path := range []string{"/login", "/register", "/logout", "/projects"} {
		req, _ := http.NewRequest("POST", e.srv.URL+path, strings.NewReader("login=session-owner&password=password-1"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Origin", "https://foreign.example")
		resp, err := independent.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("cross-origin %s: %d", path, resp.StatusCode)
		}
	}
}
