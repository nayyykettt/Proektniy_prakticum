package gitparse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"teampulse/internal/retry"
	"teampulse/internal/secure"
)

type localAccessKey struct{}

type remoteTransport struct {
	public, local http.RoundTripper
}

func (t remoteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	transport := t.public
	if allowed, _ := req.Context().Value(localAccessKey{}).(bool); allowed {
		transport = t.local
	}
	res, err := roundTripGit(transport, req)
	// go-git читает тело ответа с ошибкой целиком. Для диагностики достаточно статуса.
	if err == nil && res.StatusCode >= 300 {
		res.Body.Close()
		res.Body = http.NoBody
		res.ContentLength = 0
	}
	return res, err
}

// Повторяем только чтение Git при обрывах, 429 и временных ошибках сервера.
// Уже начатый поток pack и операции push не переигрываем.
func roundTripGit(transport http.RoundTripper, req *http.Request) (*http.Response, error) {
	replayable := req.Method == http.MethodGet && req.Body == nil ||
		req.Method == http.MethodPost && req.GetBody != nil && strings.HasSuffix(req.URL.Path, "/git-upload-pack")
	for attempt := 0; ; attempt++ {
		res, err := transport.RoundTrip(req)
		if !replayable || attempt >= 4 {
			return res, err
		}
		var hint string
		if err == nil {
			switch res.StatusCode {
			case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				hint = res.Header.Get("Retry-After")
			default:
				return res, nil
			}
		} else if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, syscall.ECONNRESET) {
			return res, err
		}
		delay := retry.Delay(200*time.Millisecond<<attempt, hint)
		if delay > 30*time.Second {
			return res, err
		}
		if res != nil {
			res.Body.Close()
		}
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(delay):
		}
		req = req.Clone(req.Context())
		if req.GetBody != nil {
			req.Body, err = req.GetBody()
			if err != nil {
				return nil, err
			}
		}
	}
}

func init() {
	public := secure.NewRemoteClient(false, 0)
	local := secure.NewRemoteClient(true, 0)
	public.Transport = remoteTransport{public: public.Transport, local: local.Transport}
	gitHTTP := githttp.NewClient(public)
	client.InstallProtocol("https", gitHTTP)
	client.InstallProtocol("http", gitHTTP)
}

// Open проверяет сохранённый источник перед подключением.
func Open(ctx context.Context, src, dir, token string, allowLocal bool) (*git.Repository, error) {
	if IsLocalPath(src) {
		if !allowLocal {
			return nil, errors.New("локальные репозитории отключены")
		}
	} else {
		u, err := secure.ValidateRemoteURL(ctx, src, allowLocal)
		if err != nil {
			return nil, err
		}
		if token != "" {
			if err := secure.ValidateTokenURL(u); err != nil {
				return nil, err
			}
		}
		src = u.String()
	}
	return open(context.WithValue(ctx, localAccessKey{}, allowLocal), src, dir, token)
}
