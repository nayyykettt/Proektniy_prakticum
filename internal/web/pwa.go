package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Only the static, anonymous shell is installable. No server-rendered page,
// API response or session cookie participates in the service worker cache.
func registerPWA(mux *http.ServeMux) {
	assets := map[string]string{}
	for name := range assetVersions {
		switch name {
		case "app.css", "design.css", "design.js", "pwa.css", "pwa.js",
			"manifest.webmanifest", "favicon.svg", "offline.html":
		default:
			if !strings.HasPrefix(name, "fonts/") && !strings.HasPrefix(name, "icon-") &&
				!(strings.HasPrefix(name, "offline") && (strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".css"))) {
				continue
			}
		}
		path := "/static/" + name
		if name == "offline.html" {
			path = "/offline"
		}
		body, _ := staticFS.ReadFile("static/" + name)
		sum := sha256.Sum256(body)
		assets[path] = "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	}
	// json.Marshal sorts map keys, keeping the version stable between builds.
	index, _ := json.Marshal(assets)
	script, _ := staticFS.ReadFile("static/sw.js")
	hash := sha256.New()
	hash.Write(index)
	hash.Write(script)
	worker := fmt.Sprintf("const ASSETS = %s;\nconst CACHE = 'teampulse-shell-%x';\n%s", index, hash.Sum(nil)[:12], script)
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		fmt.Fprint(w, worker)
	})
	mux.HandleFunc("GET /offline", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		http.ServeFileFS(w, r, staticFS, "static/offline.html")
	})
	mux.HandleFunc("GET /static/manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		http.ServeFileFS(w, r, staticFS, "static/manifest.webmanifest")
	})
}
