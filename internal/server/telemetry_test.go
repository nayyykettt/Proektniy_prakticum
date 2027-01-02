package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthAndPrivateTelemetry(t *testing.T) {
	e := newEnv(t)
	res, body := e.api(t, "GET", "/metrics", "")
	if res.StatusCode == 200 || strings.Contains(body, "teampulse_http") {
		t.Fatal("public metrics")
	}
	res, _ = e.api(t, "GET", "/api/projects/789456123?token=must-not-leak", "")
	rid := res.Header.Get("X-Request-ID")
	if rid == "" {
		t.Fatal("missing request ID")
	}
	rec := httptest.NewRecorder()
	e.app.Telemetry.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	data := rec.Body.String()
	for _, want := range []string{"go_goroutines", "teampulse_db_wait_seconds_total", "teampulse_http_duration_seconds_count", `route="GET /api/projects/{id}"`, `status="4xx"`} {
		if !strings.Contains(data, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, secret := range []string{"789456123", "api-token", "must-not-leak", rid} {
		if strings.Contains(data, secret) {
			t.Error("unbounded or private label")
		}
	}
	// The public probe needs no auth; the same isolated scrape remains private.
	if res, _ := e.api(t, "GET", "/readyz", ""); res.StatusCode != 200 {
		t.Fatal("healthy store not ready")
	}
	scrape := func() string {
		rec := httptest.NewRecorder()
		e.app.Telemetry.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
		return rec.Body.String()
	}
	if !strings.Contains(scrape(), "\nteampulse_ready 1\n") {
		t.Fatal("missing healthy readiness metric")
	}
	if err := e.app.Store.Close(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"/livez": 200, "/readyz": 503, "/healthz": 503} {
		resp, err := http.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want || resp.Header.Get("X-Request-ID") == rid {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
	data = scrape()
	for _, want := range []string{"\nteampulse_ready 0\n", `teampulse_http_requests_total{status="5xx"} 0`, `route="GET /readyz",status="5xx"`} {
		if !strings.Contains(data, want) {
			t.Errorf("missing %s", want)
		}
	}
}
