package gitparse

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"teampulse/internal/secure"
)

type localAccessKey struct{}

type remoteTransport struct {
	public, local http.RoundTripper
}

func (t remoteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if allowed, _ := req.Context().Value(localAccessKey{}).(bool); allowed {
		return t.local.RoundTrip(req)
	}
	return t.public.RoundTrip(req)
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
		src = u.String()
	}
	return open(context.WithValue(ctx, localAccessKey{}, allowLocal), src, dir, token)
}
