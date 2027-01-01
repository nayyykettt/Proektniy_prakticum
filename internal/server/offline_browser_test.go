//go:build reviewui

package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOfflineBrowser(t *testing.T) {
	bin := os.Getenv("TEAMPULSE_CHROME_BIN")
	if bin == "" {
		t.Skip("set TEAMPULSE_CHROME_BIN")
	}
	e, _, id := offlineProject(t)
	e.signup(t, "offline-next", "next-password")
	if _, err := e.app.Sync(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	offlinePullFixture(t, e, id)
	var disconnected, broken, updated atomic.Bool
	// Cut all browser traffic, including worker requests, across a full restart.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/test/break":
			broken.Store(true)
			return
		case "/test/update":
			updated.Store(true)
			return
		case "/test/disconnect":
			disconnected.Store(true)
			return
		case "/test/reconnect":
			disconnected.Store(false)
			return
		}
		if disconnected.Load() {
			panic(http.ErrAbortHandler)
		}
		if strings.HasSuffix(r.URL.Path, "/offline") && strings.HasPrefix(r.URL.Path, "/api/projects/") && broken.Swap(false) {
			w.Header().Set("Content-Length", "1024")
			w.WriteHeader(200)
			_, _ = w.Write([]byte("{"))
			return
		}
		if updated.Load() && r.URL.Path == "/sw.js" {
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte("// test version 2\n"))
		}
		e.srv.Config.Handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	cmd := exec.CommandContext(t.Context(), "node", "testdata/offline_browser.cjs", srv.URL, bin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Log(string(out))
	_, audit, _, _, err := e.app.Store.Pulls(t.Context(), id)
	if err != nil || len(audit) != 1 {
		t.Fatal(err, audit)
	}
}

func TestOfflineFirefoxBrowser(t *testing.T) {
	bin := os.Getenv("TEAMPULSE_FIREFOX_BIN")
	if bin == "" {
		t.Skip("set TEAMPULSE_FIREFOX_BIN")
	}
	e, _, id := offlineProject(t)
	if _, err := e.app.Sync(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "node", "testdata/offline_firefox.cjs", e.srv.URL, bin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Log(string(out))
}
