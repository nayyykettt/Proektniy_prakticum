//go:build reviewui

package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"teampulse/internal/domain"
)

// Only a fresh fixture database and isolated Chromium profile. OAuth
// credentials are injected by fixture server, never contacting providers.
func TestAccountDeletionBrowser(t *testing.T) {
	bin := os.Getenv("TEAMPULSE_CHROME_BIN")
	if bin == "" {
		t.Skip("set TEAMPULSE_CHROME_BIN")
	}
	e := newEnv(t)
	e.signup(t, "acct-browser", "browser-password")
	oauth, err := e.app.Store.OAuthUser(t.Context(), "google", "fixture-subject")
	if err != nil {
		t.Fatal(err)
	}
	auth := NewAuth(e.app)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/test-oauth" {
			if err := auth.LoginOAuth(w, r, "google", "fixture-subject"); err != nil {
				http.Error(w, "fixture auth failed", 500)
				return
			}
			http.Redirect(w, r, "/account", 303)
			return
		}
		e.srv.Config.Handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	cmd := exec.CommandContext(t.Context(), "node", "testdata/account_browser.cjs", srv.URL, bin, oauth.Login)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	} else {
		t.Log(string(out))
	}
	if _, _, err = e.app.Store.UserByLogin(t.Context(), "acct-browser"); err != domain.ErrNotFound {
		t.Fatal("password fixture not deleted", err)
	}
	if _, err = e.app.Store.GetUser(t.Context(), oauth.ID); err != domain.ErrNotFound {
		t.Fatal("OAuth fixture not deleted", err)
	}
}
