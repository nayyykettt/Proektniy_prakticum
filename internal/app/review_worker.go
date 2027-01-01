package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/provider"
)

// Опрос Telegram и расчёт сроков не ждут долгой загрузки списка PR.
func (a *App) StartReviews(ctx context.Context) {
	a.wg.Go(func() {
		if defaultBot().ready() {
			if err := a.Store.WakeReviewNotices(ctx); err != nil {
				a.Log.Warn("review notifications", "err", err)
			}
		}
		a.runReviewLoop(ctx, 10*time.Second, a.reviewTick)
	})
	a.wg.Go(func() { a.runReviewLoop(ctx, 10*time.Second, a.syncReviewProject) })
	a.wg.Go(func() {
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ps, e := a.Store.ListProjects(ctx)
				if e == nil {
					e = a.pollTelegram(ctx, ps)
				}
				if e != nil && !errors.Is(e, domain.ErrSyncActive) {
					a.Log.Warn("review bot", "err", e)
				}
			}
		}
	})
}

func (a *App) runReviewLoop(ctx context.Context, interval time.Duration, process func(context.Context, domain.Project) error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		projects, err := a.Store.ListProjects(ctx)
		if err != nil {
			a.Log.Warn("review projects", "err", err)
		}
		for _, p := range projects {
			if ctx.Err() != nil {
				return
			}
			if err = process(ctx, p); err != nil && !errors.Is(err, domain.ErrSyncActive) && ctx.Err() == nil {
				a.Log.Warn("review worker", "project", p.ID, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *App) syncReviewProject(ctx context.Context, p domain.Project) error {
	if p.Provider == domain.ProviderT1Code || provider.NewGitHub(p.RepoURL, "") == nil {
		return nil
	}
	meta, e := a.Store.PullMeta(ctx, p.ID)
	if e != nil {
		return e
	}
	now := time.Now().UTC()
	if meta.Authenticated == p.HasToken && now.Before(meta.RetryAt) {
		return nil
	}
	n, iid, e := a.Store.PendingHook(ctx, p.ID)
	if e != nil {
		return e
	}
	if n != 0 {
		e = a.RefreshOnePull(ctx, p.ID, iid)
		if e == nil {
			return a.Store.FinishHooks(ctx, p.ID, n, iid)
		}
		if errors.Is(e, domain.ErrSyncActive) {
			return e
		}
		if err := a.Store.RetryHooks(ctx, p.ID, n, iid, now.Add(30*time.Second)); err != nil {
			return err
		}
		return e
	}
	// Не расходуем анонимную квоту на ещё не импортированные репозитории.
	interval := 10 * time.Minute
	if !p.HasToken {
		if meta.Updated.IsZero() && p.LastSyncAt == nil {
			return nil
		}
		interval = 65 * time.Minute
	}
	last := meta.LastAttempt
	if meta.Updated.After(last) {
		last = meta.Updated
	}
	if meta.Authenticated == p.HasToken && now.Before(last.Add(interval)) {
		return nil
	}
	return a.RefreshPulls(ctx, p.ID)
}

// Следующее пробуждение можно вычислить из сохранённых условий. Смена
// назначения, привязка чата или новый снимок PR инвалидируют эту дату.
func (s *flowState) nextRun(now time.Time) time.Time {
	next := now.Add(24 * time.Hour)
	earlier := func(t time.Time) {
		if t.Before(next) {
			next = t
		}
	}
	for _, retry := range s.AutoRetry {
		earlier(retry)
	}
	for _, d := range s.Members {
		if d.Until != "" {
			end, err := time.ParseInLocation(time.DateOnly, d.Until, s.Policy.location())
			if err == nil {
				earlier(end.AddDate(0, 0, 1))
			}
		}
	}
	for _, x := range s.Cycles {
		if s.waitingForSync(x.IID) || !x.active() || x.AwaitingDetails || x.Late {
			continue
		}
		earlier(x.Due)
		if rem := x.Due.Add(-time.Hour * time.Duration(x.Terms.Reminder)); rem.After(now) {
			earlier(rem)
		}
	}
	if s.bot().ready() && s.Policy.Telegram {
		for _, j := range s.Jobs {
			if j.Done || s.waitingForSync(s.Cycles[j.Cycle-1].IID) {
				continue
			}
			if d := s.Members[j.Recipient]; d != nil && d.Chat != 0 && d.Chat == d.TGUser && d.Status != "fired" {
				if s.BotRetryAt.After(j.Next) {
					earlier(s.BotRetryAt)
				} else {
					earlier(j.Next)
				}
			}
		}
	}
	return next.UTC()
}

func (a *App) reviewTick(ctx context.Context, p domain.Project) error {
	due, generation, e := a.Store.ReviewDue(ctx, p.ID)
	if e != nil || !due {
		return e
	}
	if !a.acquire(p.ID) {
		return domain.ErrSyncActive
	}
	defer a.release(p.ID)
	s := newFlow()
	v, e := a.Store.ReadFlow(ctx, p.ID, s, true)
	if e != nil {
		return e
	}
	defer a.Store.ReleaseFlow(p.ID, v)
	before, err := json.Marshal(s)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if s.AutoAssign {
		// Список проектов мог быть прочитан до смены токена или источника.
		p, e = a.Store.GetProject(ctx, p.ID)
		if e != nil {
			return e
		}
		for iid, retry := range s.AutoRetry {
			if !retry.After(now) {
				delete(s.AutoRetry, iid)
			}
		}
	}
	for k, d := range s.Members {
		if d.Until != "" && d.Until < now.In(s.Policy.location()).Format(time.DateOnly) {
			d.Status = "active"
			d.From = ""
			d.Until = ""
			s.log(now, 0, "TeamPulse", "Возвращение @"+k)
		}
	}
	f, e := a.loadBoard(ctx, p, s, now)
	if e != nil {
		return e
	}
	entries, assignErr := a.assignQueue(ctx, p, v, f)
	if assignErr != nil && !errors.Is(assignErr, domain.ErrInvalid) {
		return assignErr
	}
	s.schedule(now)
	scheduled, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if len(entries) > 0 || !bytes.Equal(before, scheduled) {
		if e = a.Store.SaveFlow(context.WithoutCancel(ctx), p.ID, v, s, entries...); e != nil {
			return e
		}
	}
	if s.bot().ready() {
		save := func() error { return a.Store.SaveFlow(context.WithoutCancel(ctx), p.ID, v, s) }
		if e = f.deliver(ctx, p.ID, save); e != nil {
			return e
		}
	}
	// Сбой публикации не должен задерживать напоминания и сверку других PR.
	if assignErr != nil {
		return assignErr
	}
	next := s.nextRun(now)
	if s.AutoAssign && f.RetryAt.After(now) && f.RetryAt.Before(next) {
		next = f.RetryAt
	}
	return a.Store.ScheduleReviews(ctx, p.ID, v, generation, next)
}
