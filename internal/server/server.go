// Package server собирает HTTP-обработчики API и веб-интерфейса в один handler.
package server

import (
	"context"
	"net/http"
	"time"

	"teampulse/internal/api"
	"teampulse/internal/app"
	"teampulse/internal/httpx"
	"teampulse/internal/web"
)

// NewAuth создаёт аутентификацию из конфигурации приложения.
func NewAuth(a *app.App) *httpx.Auth {
	return &httpx.Auth{
		Box: a.Box, Users: a.Store, APIToken: a.Cfg.APIToken, SecureCookie: a.Cfg.CookieSecure, TrustLocalProxy: a.Cfg.TrustLocalProxy,
	}
}

// New возвращает корневой handler со всеми маршрутами и middleware.
func New(a *app.App, auth *httpx.Auth) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	ready := func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := a.Store.Ping(ctx); err != nil {
			httpx.JSONError(w, http.StatusServiceUnavailable, "база данных недоступна")
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
	mux.HandleFunc("GET /healthz", ready)
	mux.HandleFunc("GET /readyz", ready)
	(&api.Handler{App: a, Auth: auth}).Register(mux)
	pages, err := web.New(a, auth)
	if err != nil {
		return nil, err
	}
	pages.Register(mux)
	return httpx.Chain(mux, httpx.Logging(a.Log, a.Telemetry), httpx.SecurityHeaders, http.NewCrossOriginProtection().Handler, httpx.LimitBody(1<<20)), nil
}
