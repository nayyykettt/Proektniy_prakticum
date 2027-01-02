package telemetry

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPBucketsAndBusinessTraffic(t *testing.T) {
	m := New(func() sql.DBStats { return sql.DBStats{} })
	scrape := func() string {
		w := httptest.NewRecorder()
		m.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		return w.Body.String()
	}
	if data := scrape(); !strings.Contains(data, `teampulse_http_requests_total{status="5xx"} 0`) || strings.Contains(data, "\nteampulse_ready ") {
		t.Fatal("incorrect startup metrics")
	}
	m.HTTP("GET /healthz", 503, time.Millisecond)
	m.HTTP("GET /readyz", 200, time.Millisecond)
	m.HTTP("GET /livez", 200, time.Millisecond)
	m.HTTP("GET /projects/{id}", 500, 38500*time.Millisecond)
	data := scrape()
	for _, s := range []string{`teampulse_http_requests_total{status="5xx"} 1`, `teampulse_http_requests_total{status="2xx"} 0`, `route="GET /projects/{id}",status="5xx",le="30"} 0`, `route="GET /projects/{id}",status="5xx",le="60"} 1`, "\nteampulse_ready 1\n"} {
		if !strings.Contains(data, s) {
			t.Errorf("missing %s", s)
		}
	}
}

func TestProviderTelemetryWithDefaultTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "17")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	m := New(func() sql.DBStats { return sql.DBStats{} })
	c := &http.Client{Timeout: 2 * time.Second}
	m.ObserveClient("github", c)
	res, err := c.Get(srv.URL + "/example?sample=private-value")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	data := w.Body.String()
	for _, s := range []string{`teampulse_provider_errors_total{provider="github",reason="429"} 1`, `teampulse_provider_remaining{provider="github"} 17`} {
		if !strings.Contains(data, s) {
			t.Errorf("missing %s", s)
		}
	}
	if strings.Contains(data, "private-value") {
		t.Error("request details in provider metrics")
	}
}
