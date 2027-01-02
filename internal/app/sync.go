package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/telemetry"
)

// IsRunning сообщает, идёт ли синхронизация проекта.
func (a *App) IsRunning(id int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running[id]
}

func (a *App) acquire(id int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running[id] {
		return false
	}
	a.running[id] = true
	return true
}

func (a *App) release(id int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.running, id)
}

// SyncResult — итог синхронизации.
type SyncResult struct {
	NewCommits    int      `json:"new_commits"`
	Skipped       int      `json:"skipped_commits"`
	Truncated     bool     `json:"truncated"`
	MergeRequests int      `json:"merge_requests"`
	Issues        int      `json:"issues"`
	Assigned      int      `json:"assigned"`
	Warnings      []string `json:"warnings,omitempty"`
	Status        string   `json:"status"`
	Duration      string   `json:"duration"`
}

// StartSyncs runs once before HTTP and periodic workers. Only one process
// may own the database. A durable running marker survives SIGKILL and SIGTERM.
func (a *App) StartSyncs(ctx context.Context) error {
	a.lifetime = ctx
	projects, err := a.Store.ListProjects(ctx)
	if err != nil {
		return err
	}
	for _, p := range projects {
		if p.SyncStatus == domain.SyncRunning {
			a.Log.Info("возобновление синхронизации", "project", p.ID)
			if err := a.SyncAsync(p.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// beginSync persists acceptance before an asynchronous caller gets a response.
// Keep the prior status for incremental provider reads.
func (a *App) beginSync(ctx context.Context, id int64) (domain.Project, error) {
	if !a.acquire(id) {
		return domain.Project{}, domain.ErrSyncActive
	}
	p, err := a.Store.GetProject(ctx, id)
	if err == nil {
		err = a.Store.SetSyncState(ctx, id, domain.SyncRunning, "", "")
	}
	if err != nil {
		a.release(id)
		a.Log.Error("не удалось начать синхронизацию", "project", id, "err", err)
	}
	return p, err
}

func (a *App) SyncAsync(id int64) error {
	return a.SyncAsyncRequest(id, "")
}

// SyncAsyncRequest carries only the request ID past the HTTP response.
func (a *App) SyncAsyncRequest(id int64, requestID string) error {
	ctx := telemetry.WithRequestID(a.lifetime, requestID)
	p, err := a.beginSync(ctx, id)
	if err != nil {
		return err
	}
	a.wg.Go(func() {
		if _, err := a.syncLocked(ctx, p); err != nil {
			a.Log.Warn("синхронизация завершилась с ошибкой", "project", id, "err", err)
		}
	})
	return nil
}

func (a *App) Sync(ctx context.Context, id int64) (SyncResult, error) {
	p, err := a.beginSync(ctx, id)
	if err != nil {
		return SyncResult{}, err
	}
	return a.syncLocked(ctx, p)
}

func (a *App) enterImport(ctx context.Context) error {
	select {
	case a.imports <- struct{}{}:
		a.Telemetry.Enter()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (a *App) leaveImport() {
	a.Telemetry.Leave()
	<-a.imports
}

func (a *App) syncLocked(ctx context.Context, p domain.Project) (res SyncResult, err error) {
	id := p.ID
	defer a.release(id)
	start := time.Now()
	log := a.Log.With("project", id)
	if rid := telemetry.RequestID(ctx); rid != "" {
		log = log.With("request_id", rid)
	}
	defer func() {
		result := res.Status
		if ctx.Err() != nil {
			result = "cancelled"
		}
		a.Telemetry.Sync(result, time.Since(start))
	}()
	var head string
	defer func() {
		res.Duration = time.Since(start).Round(time.Millisecond).String()
		if a.lifetime.Err() != nil && ctx.Err() != nil {
			res.Status = domain.SyncRunning
			err = ctx.Err()
			log.Info("импорт продолжится при запуске")
			return
		}
		msg := strings.Join(res.Warnings, "; ")
		if err != nil {
			res.Status = domain.SyncFailed
			msg = err.Error()
			log.Warn("ошибка синхронизации", "err", err)
		}
		final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if e := a.Store.SetSyncState(final, id, res.Status, msg, head); e != nil {
			log.Error("не записан итог синхронизации", "err", e)
			res.Status = domain.SyncFailed
			err = errors.Join(err, fmt.Errorf("сохранение итога синхронизации: %w", e))
			return
		}
		log.Info("синхронизация завершена", "status", res.Status, "commits", res.NewCommits, "duration", res.Duration)
	}()
	if err = a.enterImport(ctx); err != nil {
		return res, err
	}
	defer a.leaveImport()
	log.Info("синхронизация начата")
	head, err = a.syncGit(ctx, p, &res)
	if err != nil {
		return res, err
	}
	res.Status = domain.SyncOK
	p.LastSyncedSHA = head

	if provErr := a.syncProvider(ctx, p, &res); provErr != nil {
		res.Status = domain.SyncPartial
		res.Warnings = append(res.Warnings, provErr.Error())
		log.Warn("ошибка провайдера", "err", provErr)
	}
	if res.Truncated {
		res.Status = domain.SyncPartial
		res.Warnings = append(res.Warnings, fmt.Sprintf("загружено %d коммитов (лимит MAX_COMMITS), остальная история догрузится при следующих синхронизациях", res.NewCommits))
	}
	if res.Skipped > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("пропущено коммитов с некорректной датой: %d", res.Skipped))
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	return res, nil
}
