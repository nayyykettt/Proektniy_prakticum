package secure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestEncryptRoundTrip(t *testing.T) {
	b, _ := NewBox([]byte("0123456789abcdef-secret"))
	enc, err := b.Encrypt("glpat-token")
	if err != nil {
		t.Fatal(err)
	}
	if string(enc) == "glpat-token" {
		t.Fatal("токен не зашифрован")
	}
	got, err := b.Decrypt(enc)
	if err != nil || got != "glpat-token" {
		t.Fatalf("got %q, %v", got, err)
	}

	other, _ := NewBox([]byte("another-secret-value!!"))
	if _, err := other.Decrypt(enc); err == nil {
		t.Fatal("расшифровка чужим ключом должна падать")
	}
}

func TestSession(t *testing.T) {
	b, _ := NewBox([]byte("0123456789abcdef-secret"))
	s := b.NewSession("admin", time.Hour)
	if role, ok := b.ParseSession(s); !ok || role != "admin" {
		t.Fatalf("role=%q ok=%v", role, ok)
	}
	if _, ok := b.ParseSession(s + "x"); ok {
		t.Fatal("подделанная подпись принята")
	}
	if _, ok := b.ParseSession("viewer|99999999999|abc.bad"); ok {
		t.Fatal("неподписанная сессия принята")
	}
	expired := b.NewSession("admin", -time.Minute)
	if _, ok := b.ParseSession(expired); ok {
		t.Fatal("просроченная сессия принята")
	}
	if !b.CheckCSRF(s, b.CSRFToken(s)) || b.CheckCSRF(s, "nope") {
		t.Fatal("CSRF-проверка работает неверно")
	}
}

func TestValidateRemoteURL(t *testing.T) {
	ctx := context.Background()
	bad := []string{"ftp://x.ru/r.git", "https://user:pass@host.ru/r", "not a url", "http://example.com/r.git", "https://127.0.0.1/r.git", "https://localhost/r.git"}
	for _, u := range bad {
		if _, err := ValidateRemoteURL(ctx, u, false); err == nil {
			t.Errorf("%q должен быть отклонён", u)
		}
	}
	if _, err := ValidateRemoteURL(ctx, "http://127.0.0.1:3000/r.git", true); err != nil {
		t.Errorf("в dev-режиме локальный адрес разрешён: %v", err)
	}
}

func TestRemoteAddressPolicy(t *testing.T) {
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "100.64.0.1", "169.254.1.1", "::ffff:127.0.0.1", "fe80::1", "64:ff9b::a00:1", "2002:a00:1::1"} {
		if isPublicAddress(netip.MustParseAddr(raw)) {
			t.Errorf("non-public address accepted: %s", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !isPublicAddress(netip.MustParseAddr(raw)) {
			t.Errorf("public address rejected: %s", raw)
		}
	}
	transport := NewRemoteClient(false, time.Second).Transport.(httpsOnlyTransport).Transport
	if transport.Proxy != nil {
		t.Fatal("proxy would bypass address validation")
	}
	if conn, err := transport.DialContext(context.Background(), "tcp", "127.0.0.1:443"); err == nil {
		conn.Close()
		t.Fatal("protected transport dialed a local address")
	}
}

func TestRemoteClientRedirectPolicy(t *testing.T) {
	client := NewRemoteClient(true, time.Second)
	original := httptest.NewRequest(http.MethodGet, "https://git.example.test/project", nil)
	for _, target := range []string{"https://other.example.test/project", "http://git.example.test/project", "https://git.example.test:8080/project"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if err := client.CheckRedirect(req, []*http.Request{original}); err != http.ErrUseLastResponse {
			t.Errorf("redirect should stop at origin boundary: %s", target)
		}
	}
	same := httptest.NewRequest(http.MethodGet, "https://git.example.test/new-path", nil)
	if err := client.CheckRedirect(same, []*http.Request{original}); err != nil {
		t.Fatalf("same-origin redirect: %v", err)
	}
}
