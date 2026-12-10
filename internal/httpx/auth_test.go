package httpx

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	for _, tc := range []struct {
		name      string
		remote    string
		forwarded string
		want      string
	}{
		{"direct", "203.0.113.1:1234", "", "203.0.113.1"},
		{"untrusted header", "203.0.113.1:1234", "198.51.100.2", "203.0.113.1"},
		{"local proxy", "127.0.0.1:1234", "198.51.100.2", "198.51.100.2"},
		{"IPv6 proxy", "[::1]:1234", "2001:db8::2", "2001:db8::2"},
		{"invalid header", "127.0.0.1:1234", "198.51.100.2, 203.0.113.1", "127.0.0.1"},
		{"missing header", "127.0.0.1:1234", "", "127.0.0.1"},
		{"malformed remote", "invalid", "198.51.100.2", "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/login", nil)
			r.RemoteAddr = tc.remote
			r.Header.Set("X-Real-IP", tc.forwarded)
			if got := clientIP(r); got != tc.want {
				t.Fatalf("clientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}
