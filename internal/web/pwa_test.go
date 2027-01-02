package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"teampulse/internal/httpx"
)

func TestPWAShell(t *testing.T) {
	mux := http.NewServeMux()
	(&Handler{Auth: &httpx.Auth{}}).Register(mux)
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		httpx.SecurityHeaders(mux).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s: expected anonymous public asset, got %d", path, w.Code)
		}
		return w
	}
	sw := get("/sw.js")
	if sw.Header().Get("Cache-Control") != "no-store" || !strings.Contains(sw.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("service worker headers: %v", sw.Header())
	}
	var assets map[string]string
	index, _, _ := strings.Cut(strings.TrimPrefix(sw.Body.String(), "const ASSETS = "), ";")
	if err := json.Unmarshal([]byte(index), &assets); err != nil {
		t.Fatal(err)
	}
	total := 0
	for path, digest := range assets {
		if path != "/offline" && !strings.HasPrefix(path, "/static/") {
			t.Fatalf("private route in precache: %s", path)
		}
		res := get(path)
		total += res.Body.Len()
		sum := sha256.Sum256(res.Body.Bytes())
		if digest != "sha256-"+base64.StdEncoding.EncodeToString(sum[:]) {
			t.Errorf("invalid integrity: %s", path)
		}
	}
	t.Logf("anonymous shell: %d files, %d bytes", len(assets), total)
	for _, path := range []string{"/offline", "/static/offline.js", "/static/offline.css", "/static/offline-launch.js", "/static/offline-launch.css", "/static/offline-worker.js", "/static/manifest.webmanifest"} {
		if assets[path] == "" {
			t.Errorf("missing %s", path)
		}
	}
	shell := get("/offline").Body.String()
	if !strings.Contains(shell, `id="offline-app"`) || strings.Contains(shell, "csrf") || strings.Contains(shell, "data-user") {
		t.Fatal("offline shell must be anonymous")
	}

	if !strings.Contains(shell, `id="tp-launch" hidden aria-hidden="true"`) ||
		!strings.Contains(shell, `/static/offline-launch.css`) || !strings.Contains(shell, `/static/offline-launch.js`) ||
		!strings.Contains(shell, `class="tp-launch-art"`) {
		t.Fatal("missing startup vector or fail-open hiding")
	}
	var manifest struct {
		StartURL   string `json:"start_url"`
		ID         string `json:"id"`
		Background string `json:"background_color"`
		Display    string
		Icons      []struct{ Src, Sizes, Purpose string }
	}
	if err := json.Unmarshal(get("/static/manifest.webmanifest").Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.ID != "/offline" || manifest.StartURL != "/offline" || manifest.Display != "standalone" || manifest.Background != "#ffffff" {
		t.Fatalf("invalid standalone manifest: %+v", manifest)
	}
	found := map[string]bool{}
	for _, icon := range manifest.Icons {
		config, err := png.DecodeConfig(bytes.NewReader(get(icon.Src).Body.Bytes()))
		if err != nil || fmt.Sprintf("%dx%d", config.Width, config.Height) != icon.Sizes || assets[icon.Src] == "" {
			t.Fatalf("invalid icon: %+v", icon)
		}
		found[icon.Purpose+icon.Sizes] = true
	}
	for _, key := range []string{"any192x192", "any512x512", "maskable512x512", "any1024x1024", "maskable1024x1024"} {
		if !found[key] {
			t.Errorf("missing icon: %s", key)
		}
	}
}
