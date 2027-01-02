package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"teampulse/internal/domain"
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

// SyncAsync запускает синхронизацию в фоне.
func (a *App) SyncAsync(id int64) error {
	if _, err := a.Store.GetProject(context.Background(), id); err != nil {
		return err
	}
	if !a.acquire(id) {
		return domain.ErrSyncActive
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer a.release(id)
		if _, err := a.syncLocked(context.Background(), id); err != nil {
			a.Log.Warn("синхронизация завершилась с ошибкой", "project", id, "err", err)
		}
	}()
	return nil
}

// Sync синхронизирует проект и ждёт результата.
func (a *App) Sync(ctx context.Context, id int64) (SyncResult, error) {
	if !a.acquire(id) {
		return SyncResult{}, domain.ErrSyncActive
	}
	defer a.release(id)
	return a.syncLocked(ctx, id)
}

func (a *App) syncLocked(ctx context.Context, id int64) (res SyncResult, err error) {
	start := time.Now()
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return res, err
	}
	_ = a.Store.SetSyncState(ctx, id, domain.SyncRunning, "", "")
	log := a.Log.With("project", id)
	log.Info("синхронизация начата")

	head, gitErr := a.syncGit(ctx, p, &res)
	if gitErr != nil {
		res.Status = domain.SyncFailed
		_ = a.Store.SetSyncState(context.WithoutCancel(ctx), id, domain.SyncFailed, gitErr.Error(), "")
		log.Warn("ошибка Git", "err", gitErr)
		return res, gitErr
	}

	res.Status = domain.SyncOK
	p.LastSyncedSHA = head

	if provErr := a.syncProvider(ctx, p, &res); provErr != nil {
		res.Status = domain.SyncPartial
		res.Warnings = append(res.Warnings, provErr.Error())
		log.Warn("ошибка Т1 Код", "err", provErr)
	}
	if res.Truncated {
		res.Status = domain.SyncPartial
		res.Warnings = append(res.Warnings, fmt.Sprintf("загружено %d коммитов (лимит MAX_COMMITS), остальная история догрузится при следующих синхронизациях", res.NewCommits))
	}
	if res.Skipped > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("пропущено коммитов с некорректной датой: %d", res.Skipped))
	}
	syncErr := strings.Join(res.Warnings, "; ")
	_ = a.Store.SetSyncState(context.WithoutCancel(ctx), id, res.Status, syncErr, head)
	res.Duration = time.Since(start).Round(time.Millisecond).String()
	log.Info("синхронизация завершена", "status", res.Status, "commits", res.NewCommits, "mrs", res.MergeRequests,
		"issues", res.Issues, "duration", res.Duration)
	return res, nil
}
