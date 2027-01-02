package secure

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ValidateRemoteURL проверяет схему, структуру и адрес назначения.
func ValidateRemoteURL(ctx context.Context, raw string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.Opaque != "" {
		return nil, errors.New("некорректный URL")
	}
	if u.Scheme != "https" && !(allowPrivate && u.Scheme == "http") {
		return nil, errors.New("разрешены только https-адреса")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("не указывайте учётные данные, параметры или фрагмент в URL")
	}
	if !allowPrivate {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err := publicAddresses(ctx, u.Hostname()); err != nil {
			return nil, err
		}
	}
	return u, nil
}

// ValidateTokenURL дополнительно проверяет транспорт для передачи токена.
// Для локальных тестов допускается HTTP по явному loopback IP без DNS.
func ValidateTokenURL(u *url.URL) error {
	if u.Scheme == "https" {
		return nil
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && err == nil && ip.IsLoopback() {
		return nil
	}
	return errors.New("для передачи токена нужен HTTPS или локальный IP loopback")
}

// NewRemoteClient проверяет адрес при подключении и допускает редиректы в пределах origin.
func NewRemoteClient(allowPrivate bool, timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // DNS и подключение должны проходить через этот транспорт.
	transport.MaxResponseHeaderBytes = 1 << 20
	var roundTripper http.RoundTripper = transport
	if !allowPrivate {
		transport.DialContext = dialPublic
		roundTripper = httpsOnlyTransport{transport}
	}
	return &http.Client{Transport: roundTripper, Timeout: timeout, CheckRedirect: SameOriginRedirect}
}

type httpsOnlyTransport struct{ *http.Transport }

func (t httpsOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, errors.New("разрешены только https-адреса")
	}
	return t.Transport.RoundTrip(req)
}

// SameOriginRedirect запрещает пересылку авторизации на другой origin.
func SameOriginRedirect(req *http.Request, via []*http.Request) error {
	origin := via[0].URL
	if len(via) >= 10 || req.URL.User != nil || req.URL.Scheme != origin.Scheme ||
		!strings.EqualFold(req.URL.Host, origin.Host) {
		return http.ErrUseLastResponse
	}
	return nil
}

func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ips, err := publicAddresses(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	for _, ip := range ips {
		var conn net.Conn
		conn, err = dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

func publicAddresses(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("хост %q не найден", host)
	}
	for _, ip := range ips {
		if !isPublicAddress(ip) {
			return nil, fmt.Errorf("адрес %q ведёт во внутреннюю или зарезервированную сеть", host)
		}
	}
	return ips, nil
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

var specialNetworks = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func isPublicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, reserved := range specialNetworks {
		if reserved.Contains(ip) {
			return false
		}
	}
	return true
}
