// Package telemetry collects operational signals separately from team analytics.
package telemetry

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	registry     *prometheus.Registry
	httpTime     *prometheus.HistogramVec
	httpRequests *prometheus.CounterVec
	ready        *prometheus.GaugeVec
	syncTime     *prometheus.HistogramVec
	active       prometheus.Gauge
	failures     *prometheus.CounterVec
	quota        *prometheus.GaugeVec
}

func New(stats func() sql.DBStats) *Metrics {
	m := &Metrics{
		registry:     prometheus.NewRegistry(),
		httpTime:     prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "teampulse_http_duration_seconds", Help: "HTTP latency by ServeMux pattern and status class.", Buckets: append(append([]float64(nil), prometheus.DefBuckets...), 15, 30, 60, 120, 300)}, []string{"route", "status"}),
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "teampulse_http_requests_total", Help: "Non-probe HTTP responses by status class."}, []string{"status"}),
		ready:        prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "teampulse_ready", Help: "Result of last completed readiness check (1=ready); absent until first check."}, nil),
		syncTime:     prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "teampulse_sync_duration_seconds", Help: "Full imports including queue wait and finalization.", Buckets: []float64{.1, .5, 1, 5, 10, 30, 60, 120, 300, 600, 1800}}, []string{"result"}),
		active:       prometheus.NewGauge(prometheus.GaugeOpts{Name: "teampulse_imports_active", Help: "Occupied import slots including PR refreshes."}),
		failures:     prometheus.NewCounterVec(prometheus.CounterOpts{Name: "teampulse_provider_errors_total", Help: "Failed provider HTTP attempts including retries."}, []string{"provider", "reason"}),
		quota:        prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "teampulse_provider_remaining", Help: "Last reported remaining API calls across credentials."}, []string{"provider"}),
	}
	for _, status := range []string{"1xx", "2xx", "3xx", "4xx", "5xx"} {
		m.httpRequests.WithLabelValues(status)
	}
	for _, result := range []string{"ok", "partial", "failed", "cancelled"} {
		m.syncTime.WithLabelValues(result)
	}
	m.registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}), m.httpTime, m.httpRequests, m.ready, m.syncTime, m.active, m.failures, m.quota,
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "teampulse_db_wait_seconds_total", Help: "Total connection pool wait (excludes SQLite busy time)."}, func() float64 { return stats().WaitDuration.Seconds() }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "teampulse_db_wait_total", Help: "Connection pool waits."}, func() float64 { return float64(stats().WaitCount) }))
	return m
}
func (m *Metrics) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{}))
	return mux
}
func (m *Metrics) HTTP(pattern string, status int, d time.Duration) {
	if pattern == "" {
		pattern = "unmatched"
	}
	class := strconv.Itoa(status/100) + "xx"
	m.httpTime.WithLabelValues(pattern, class).Observe(d.Seconds())
	switch pattern {
	case "GET /healthz", "GET /readyz":
		var ready float64
		if status == http.StatusOK {
			ready = 1
		}
		m.ready.WithLabelValues().Set(ready)
	case "GET /livez":
	// Liveness does not test the database.
	default:
		m.httpRequests.WithLabelValues(class).Inc()
	}
}
func (m *Metrics) Sync(result string, d time.Duration) {
	m.syncTime.WithLabelValues(result).Observe(d.Seconds())
}
func (m *Metrics) Enter() { m.active.Inc() }
func (m *Metrics) Leave() { m.active.Dec() }

type transport struct {
	*Metrics
	name string
	next http.RoundTripper
}

func (m *Metrics) ObserveClient(name string, c *http.Client) {
	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = transport{m, name, next}
}
func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.next.RoundTrip(req)
	if err != nil {
		t.failures.WithLabelValues(t.name, "network").Inc()
		return res, err
	}
	if res.StatusCode >= 400 {
		reason := strconv.Itoa(res.StatusCode/100) + "xx"
		if res.StatusCode == 429 {
			reason = "429"
		}
		t.failures.WithLabelValues(t.name, reason).Inc()
	}
	for _, header := range []string{"X-RateLimit-Remaining", "RateLimit-Remaining"} {
		if n, e := strconv.ParseUint(res.Header.Get(header), 10, 63); e == nil {
			t.quota.WithLabelValues(t.name).Set(float64(n))
			break
		}
	}
	return res, nil
}

type requestKey struct{}

func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestKey{}, id)
}
func RequestID(ctx context.Context) string { id, _ := ctx.Value(requestKey{}).(string); return id }
