package httpx

import (
	"net/http"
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
			if tc.remote == "127.0.0.1:1234" && clientIP(r, false) != "127.0.0.1" {
				t.Fatal("untrusted X-Real-IP")
			}
			if got := clientIP(r, true); got != tc.want {
				t.Fatalf("clientIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestServiceTokenOnlyForAPI(t *testing.T) {
	a := Auth{APIToken: "test"}
	req := httptest.NewRequest("GET", "/projects/1?from=a&to=b", nil)
	req.Header.Set("Authorization", "Bearer test")
	w := httptest.NewRecorder()
	a.Web(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("service token accepted by web") })).ServeHTTP(w, req)
	location, err := w.Result().Location()
	if err != nil || location.Path != "/login" || location.Query().Get("next") != req.URL.RequestURI() {
		t.Fatalf("redirect: %v %v", location, err)
	}
}

func TestSafeNextRejectsControlCharacters(t *testing.T) {
	for _, next := range []string{"/\t/other.example", "/\r/other.example", "/\n/other.example"} {
		if SafeNext(next) != "/" {
			t.Errorf("accepted %q", next)
		}
	}
}
