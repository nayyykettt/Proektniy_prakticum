package httpx

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"teampulse/internal/secure"
	"teampulse/internal/storage"
)

func rememberTestAuth(t *testing.T) (*Auth, *storage.Store) {
	t.Helper()
	db, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := secure.NewBox([]byte("test-only key for browser sessions"))
	if err != nil {
		t.Fatal(err)
	}
	return &Auth{Users: db, Box: box, SecureCookie: true}, db
}

func rememberTestCookies(t *testing.T, w *httptest.ResponseRecorder) (session, view *http.Cookie) {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		switch c.Name {
		case cookieName:
			session = c
		case "tp_view":
			view = c
		}
	}
	if session == nil || view == nil {
		t.Fatal("session or offline marker cookie missing")
	}
	return
}

func TestRememberSessionPolicy(t *testing.T) {
	auth, store := rememberTestAuth(t)
	r := httptest.NewRequest(http.MethodPost, "/register", nil)
	var previous string
	user, err := auth.Register(httptest.NewRecorder(), r, "member", "test-secret-123", "test-secret-123")
	if err != nil {
		t.Fatal(err)
	}
	for _, remember := range []bool{true, false} {
		name := map[bool]string{true: "remembered", false: "ordinary"}[remember]
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			before := time.Now()
			if remember {
				_, err = auth.LoginRemember(w, r, user.Login, "test-secret-123", true)
			} else {
				_, err = auth.Login(w, r, user.Login, "test-secret-123")
			}
			if err != nil {
				t.Fatal(err)
			}
			after := time.Now()
			session, view := rememberTestCookies(t, w)
			if session.Value == previous || session.Value == "" {
				t.Fatal("cookie not newly issued")
			}
			previous = session.Value
			uid, iat, ok := auth.userSessionDetails(session.Value)
			if !ok || uid != user.ID || iat < before.Unix() || iat > after.Unix() {
				t.Fatal("invalid issue time or identity")
			}
			_, exp, ok := auth.Box.SessionDetails(session.Value)
			ttl := sessionTTL
			if remember {
				ttl = rememberTTL
			}
			if !ok || exp < before.Add(ttl).Unix() || exp > after.Add(ttl).Unix() {
				t.Fatal("unexpected server expiry")
			}
			for _, cookie := range []*http.Cookie{session, view} {
				if cookie.Path != "/" || cookie.Domain != "" || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
					t.Fatal("cookie scope or security flags changed")
				}
				if remember {
					if cookie.MaxAge != int(rememberTTL/time.Second) || cookie.Expires.Unix() != exp {
						t.Fatal("persistent cookie mismatches server expiry")
					}
				} else if cookie.MaxAge != 0 || !cookie.Expires.IsZero() {
					t.Fatal("ordinary cookie persisted")
				}
			}
			if !session.HttpOnly || view.HttpOnly || view.Value != marker(session.Value) {
				t.Fatal("invalid marker or HttpOnly flag")
			}
			for _, check := range []struct {
				hash string
				at   int64
				want bool
			}{
				{SessionHash(session.Value), exp - 1, true},
				{SessionHash(session.Value), exp, false},
				{session.Value, exp - 1, false},
			} {
				active, err := store.SessionActive(t.Context(), uid, check.hash, check.at)
				if err != nil || active != check.want {
					t.Fatal("unexpected session hash or revocation-store expiry")
				}
			}
			req := httptest.NewRequest(http.MethodGet, "/account", nil)
			req.AddCookie(session)
			called := false
			auth.Web(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				scope, offlineExpiry := auth.OfflineSession(r)
				if scope != view.Value || offlineExpiry > exp || offlineExpiry > time.Now().Add(12*time.Hour).Unix() || offlineExpiry < before.Add(sessionTTL).Unix() {
					t.Fatal("offline snapshot exceeded 12h or expired early")
				}
				if err := auth.Logout(w, r); err != nil {
					t.Fatal(err)
				}
			})).ServeHTTP(httptest.NewRecorder(), req)
			if !called || auth.LoggedIn(req) {
				t.Fatal("session failed before logout or survived logout")
			}
		})
	}
	w := httptest.NewRecorder()
	if _, err := auth.LoginRemember(w, r, user.Login, "wrong", true); !errors.Is(err, ErrBadCredentials) || len(w.Result().Cookies()) != 0 {
		t.Fatal("failed sign-in issued a cookie")
	}
}

func TestRememberedOAuthDeletionRequiresFreshIssue(t *testing.T) {
	auth, store := rememberTestAuth(t)
	r := httptest.NewRequest(http.MethodGet, "/oauth/google/callback", nil)
	w := httptest.NewRecorder()
	if err := auth.LoginOAuthRemember(w, r, "google", "sample-subject", true); err != nil {
		t.Fatal(err)
	}
	s, _ := rememberTestCookies(t, w)
	uid, _, ok := auth.userSessionDetails(s.Value)
	if !ok {
		t.Fatal("OAuth cookie rejected")
	}
	now := time.Now().Unix()
	// At the end of the remembered period the old (expiry-12h) formula
	// would incorrectly make a month-old login appear fresh again.
	lateIssued := now - int64((rememberTTL-sessionTTL)/time.Second)
	for _, tc := range []struct {
		name, raw string
		want      error
	}{
		{"fresh", s.Value, nil},
		{"older than five minutes", auth.Box.NewSession(fmt.Sprintf("remember-v1:%d:%d", uid, now-360), rememberTTL-6*time.Minute), ErrRecentOAuthRequired},
		{"last 12h", auth.Box.NewSession(fmt.Sprintf("remember-v1:%d:%d", uid, lateIssued), sessionTTL), ErrRecentOAuthRequired},
		{"legacy numeric fresh", auth.Box.NewSession(strconv.FormatInt(uid, 10), sessionTTL), nil},
		{"legacy numeric stale", auth.Box.NewSession(strconv.FormatInt(uid, 10), sessionTTL-time.Hour), ErrRecentOAuthRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.raw != s.Value {
				_, exp, ok := auth.Box.SessionDetails(tc.raw)
				if !ok {
					t.Fatal("test cookie invalid")
				}
				if err := store.CreateSession(t.Context(), uid, SessionHash(tc.raw), exp); err != nil {
					t.Fatal(err)
				}
			}
			req := httptest.NewRequest(http.MethodGet, "/account", nil)
			req.AddCookie(&http.Cookie{Name: cookieName, Value: tc.raw})
			called := false
			auth.Web(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				called = true
				if err := auth.ConfirmAccountDeletion(r, ""); !errors.Is(err, tc.want) {
					t.Fatalf("unexpected confirmation result: %v", err)
				}
			})).ServeHTTP(httptest.NewRecorder(), req)
			if !called {
				t.Fatal("registered signed session did not authenticate")
			}
		})
	}
}
