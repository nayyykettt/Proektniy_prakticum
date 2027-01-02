package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"teampulse/internal/retry"
)

func TestRetryReadOnly(t *testing.T) {
	for _, tc := range []struct {
		method string
		status int
		header string
		want   int
	}{
		{"GET", 503, "", 2}, {"GET", 429, "0", 2}, {"GET", 429, "3600", 1}, {"GET", 401, "", 1}, {"GET", 403, "", 1}, {"PUT", 503, "", 1},
	} {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				w.Header().Set("Retry-After", tc.header)
				w.WriteHeader(tc.status)
			}
		}))
		c := &T1Code{base: srv.URL, http: srv.Client(), backoff: time.Millisecond}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		resp, err := c.do(ctx, tc.method, "/", nil, nil)
		cancel()
		if resp != nil {
			resp.Body.Close()
		}
		srv.Close()
		if int(hits.Load()) != tc.want || (err == nil) != (tc.want == 2) || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%+v calls=%d err=%v", tc, hits.Load(), err)
		}
	}
	if retry.Delay(time.Millisecond, time.Now().UTC().Add(time.Minute).Format(http.TimeFormat)) < 58*time.Second {
		t.Fatal("HTTP date ignored")
	}
}

func TestGitHubInvalidResponseAndCancellation(t *testing.T) {
	for _, tc := range []string{"invalid", "timeout", "auth"} {
		t.Run(tc, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch tc {
				case "timeout":
					<-r.Context().Done()
				case "invalid":
					w.Write([]byte("{"))
				case "auth":
					w.WriteHeader(401)
				}
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			g := &GitHub{base: srv.URL, client: srv.Client()}
			var body map[string]int
			_, err := g.request(ctx, "GET", "/", nil, &body)
			if err == nil || calls.Load() != 1 {
				t.Fatal("unexpected retry or false success", err, calls.Load())
			}
			if tc == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
		})
	}
}

// A long cooldown on the first MR should stop the batch, not issue the same
// prohibited read once for every remaining MR before returning the first error.
func TestT1BatchStopsOnLongCooldown(t *testing.T) {
	var details atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /projects/group/merge_requests", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[{"iid":1},{"iid":2},{"iid":3}]`) })
	mux.HandleFunc("GET /projects/group/merge_requests/{iid}/notes", func(w http.ResponseWriter, r *http.Request) {
		details.Add(1)
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &T1Code{base: srv.URL, project: "group", http: srv.Client(), workers: 1, backoff: time.Millisecond}
	mrs, err := c.FetchMergeRequests(t.Context(), time.Time{})
	var status *APIError
	if !errors.As(err, &status) || status.Status != 429 || mrs != nil || details.Load() != 1 {
		t.Fatalf("batch after cooldown: mrs=%v err=%v requests=%d", mrs, err, details.Load())
	}
}
