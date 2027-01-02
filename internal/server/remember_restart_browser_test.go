//go:build reviewui

package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Two independent browser processes use the same disposable profile, with no
// session restore flag. No personal browser data, provisioned account or
// external identity provider is involved.
func TestRememberReopenBrowser(t *testing.T) {
	bin := os.Getenv("TEAMPULSE_CHROME_BIN")
	if bin == "" {
		t.Skip("set TEAMPULSE_CHROME_BIN")
	}
	e := newEnv(t)
	e.signup(t, "browser-fixture", "fixture-password")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fixture/login", func(w http.ResponseWriter, r *http.Request) {
		// Invoke the normal password route and let Chromium process its actual
		// Set-Cookie headers, redirect, expiry, cookie store and shutdown.
		f := url.Values{"login": {"browser-fixture"}, "password": {"fixture-password"}, "next": {"/fixture/probe"}}
		if r.URL.Query().Get("remember") == "1" {
			f.Set("remember", "1")
		}
		req := httptest.NewRequest("POST", "/login", strings.NewReader(f.Encode()))
		req.Host = r.Host
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		e.srv.Config.Handler.ServeHTTP(w, req)
	})
	mux.HandleFunc("GET /fixture/probe", func(w http.ResponseWriter, r *http.Request) {
		req := r.Clone(r.Context())
		req.URL.Path = "/api/projects"
		out := httptest.NewRecorder()
		e.srv.Config.Handler.ServeHTTP(out, req)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, markerErr := r.Cookie("tp_view")
		fmt.Fprintf(w, "RESTART_PROBE_%d MARKER_%t", out.Code, markerErr == nil)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, tc := range []struct {
		mode string
		want int
	}{{"0", 401}, {"1", 200}} {
		t.Run("remember="+tc.mode, func(t *testing.T) {
			profile := t.TempDir()
			visit := func(path string, want int, marker bool) {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, bin, "--headless", "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-extensions", "--mute-audio", "--password-store=basic", "--use-mock-keychain", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1", "--dump-dom", srv.URL+path)
				out, err := cmd.Output()
				if err != nil {
					if exit, ok := err.(*exec.ExitError); ok {
						// Output records stderr on failure. Preserve both the first
						// startup diagnostics and final fatal message without flooding CI.
						stderr := string(exit.Stderr)
						const limit = 8192
						if len(stderr) > limit {
							stderr = stderr[:limit/2] + "\n... stderr truncated ...\n" + stderr[len(stderr)-limit/2:]
						}
						t.Fatalf("%s: headless process: %v\nChromium stderr:\n%s", path, err, stderr)
					}
					t.Fatalf("%s: headless process: %v", path, err)
				}
				if !strings.Contains(string(out), "RESTART_PROBE_"+strconv.Itoa(want)+" MARKER_"+strconv.FormatBool(marker)) {
					t.Fatalf("%s: want HTTP %d and marker present=%t; got %.350s", path, want, marker, out)
				}
			}
			visit("/fixture/login?remember="+tc.mode, 200, true)
			visit("/fixture/probe", tc.want, tc.mode == "1")
		})
	}
}
