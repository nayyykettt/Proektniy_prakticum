// Package app — прикладной слой: синхронизация данных, анализ и отчёты.
// Используется HTTP API, веб-интерфейсом, планировщиком и CLI.
package app

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"teampulse/internal/config"
	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/provider"
	"teampulse/internal/secure"
	"teampulse/internal/storage"
	"teampulse/internal/zerocracy"
)

// App объединяет зависимости прикладного слоя.
type App struct {
	Cfg    *config.Config
	Store  *storage.Store
	Box    *secure.Box
	Policy zerocracy.Policy
	Log    *slog.Logger

	// NewProvider создаёт клиента платформы; подменяется в тестах.
	NewProvider func(p domain.Project, token string) (provider.Provider, error)
	NewGitHub   func(repo, token string) provider.GitHubReviews

	mu              sync.Mutex
	running         map[int64]bool
	reviewSnapshots sync.Map
	wg              sync.WaitGroup
}

// New создаёт прикладной слой.
func New(cfg *config.Config, store *storage.Store, box *secure.Box, pol zerocracy.Policy, log *slog.Logger) *App {
	a := &App{Cfg: cfg, Store: store, Box: box, Policy: pol, Log: log, running: map[int64]bool{}}
	store.ConfigureScorePolicy(pol)
	a.NewGitHub = func(repo, token string) provider.GitHubReviews {
		gh := provider.NewGitHub(repo, token)
		if gh == nil {
			return nil
		}
		return gh
	}
	httpClient := secure.NewRemoteClient(cfg.AllowLocalRepos, 60*time.Second)
	a.NewProvider = func(p domain.Project, token string) (provider.Provider, error) {
		if p.Provider != domain.ProviderT1Code {
			return nil, nil
		}
		return provider.NewT1Code(p.ProviderURL, p.ProviderProjectID, token, httpClient)
	}
	return a
}

// Wait дожидается завершения фоновых синхронизаций (graceful shutdown).
func (a *App) Wait() { a.wg.Wait() }

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", domain.ErrInvalid, fmt.Sprintf(format, args...))
}

// MetricOptions — настройки расчёта метрик из конфигурации.
func (a *App) MetricOptions() metrics.Options {
	o := metrics.DefaultOptions()
	o.WorkdayStart, o.WorkdayEnd = a.Cfg.WorkdayStart, a.Cfg.WorkdayEnd
	return o
}
