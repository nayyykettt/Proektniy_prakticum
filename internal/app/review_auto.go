package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/provider"
)

// Вызывается под теми же блокировками проекта и review_flow, что и ручное назначение.
func (a *App) setAutoAssign(ctx context.Context, p domain.Project, v int64, f *flowBoard, actor string, enabled bool) (*flowBoard, error) {
	s := f.state
	result := &flowBoard{AutoAssign: enabled, Message: "Автоназначение выключено"}
	if enabled {
		result.Message = "Автоназначение включено"
	}
	if s.AutoAssign == enabled {
		return result, nil
	}
	s.AutoAssign = enabled
	s.AutoRetry = nil
	s.log(f.now, 0, actor, result.Message)
	var entries []*domain.Assignment
	if enabled && !f.github {
		var err error
		entries, err = a.assignQueue(ctx, p, v, f)
		if err != nil {
			return nil, err
		}
		if len(entries) > 0 {
			result.Message += fmt.Sprintf(" · Назначено PR — %d", len(entries))
		} else {
			result.Message += " · Пока нет подходящих назначений"
		}
	} else if enabled && f.Publish && f.meta.Access != nil && len(s.Members) > 0 {
		result.Message += " · Запросы в GitHub отправляются по очереди"
	}
	// Сначала фиксируем согласие на публикацию. SaveFlow будит обработчик
	// GitHub, который перечитает настройку перед каждым внешним запросом.
	return result, a.Store.SaveFlow(ctx, p.ID, v, s, entries...)
}

func (f *flowBoard) autoReviewer(r *FlowRow, due time.Time) string {
	if r.Tab != "queue" || r.State != "opened" || r.Author == "" || r.NeedsSync || r.Confirming ||
		r.localPlan || len(r.assigned) > 0 || len(r.pr.Remote) > 0 || len(r.Teams) > 0 || f.state.AutoRetry[r.IID].After(f.now) {
		return ""
	}
	// Не отменяем решение человека, вернувшего эту версию PR в очередь.
	if slices.ContainsFunc(r.Cycles, func(x *Cycle) bool {
		return x.Result == "cancelled" && x.Head == r.pr.HeadSHA
	}) {
		return ""
	}
	author := f.state.Members[strings.ToLower(r.Author)]
	for _, c := range f.rank(r, due) {
		w := f.People[c.Login]
		if c.Reason != "" || c.PreviewOnly || !w.Saved || !w.Available {
			continue
		}
		if author != nil && author.Team != "" && !strings.EqualFold(author.Team, w.Team) {
			continue
		}
		// В History.Modules учитывается каталог только для новых файлов.
		// Общего языка программирования недостаточно для автоназначения.
		if h := r.pr.History[c.Login]; h != nil && (h.Files > 0 || h.Modules > 0) {
			return c.Login
		}
	}
	return ""
}

func (a *App) assignQueue(ctx context.Context, p domain.Project, v int64, f *flowBoard) ([]*domain.Assignment, error) {
	s := f.state
	if !s.AutoAssign || f.Counts["queue"] == 0 || len(s.Members) == 0 {
		return nil, nil
	}
	var gh provider.GitHubReviews
	if f.github {
		if !p.HasToken || f.meta.Access == nil || f.meta.RetryAt.After(f.now) {
			return nil, nil
		}
		token, err := a.Box.Decrypt(p.TokenEnc)
		if err != nil {
			return nil, err
		}
		gh = a.NewGitHub(p.RepoURL, token)
		if gh == nil {
			return nil, invalid("нет подключения к GitHub")
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
	}
	due := s.Policy.deadline(f.now, s.Policy.Hours)
	var entries []*domain.Assignment
	// Store.Pulls возвращает всю очередь по дате создания и номеру PR.
	// Фильтры и пагинация интерфейса к ней не применяются.
	for _, r := range f.Rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		login := f.autoReviewer(r, due)
		if login == "" {
			continue
		}
		q := FlowRequest{Action: "assign", IID: r.IID, Login: login, Reason: "Автоназначение"}
		stage := func() error { return a.Store.StageReview(ctx, p.ID, v, s, r.IID) }
		entry, err := f.assign(ctx, p, gh, q, nil, "TeamPulse", stage)
		if err != nil {
			if gh != nil && errors.Is(err, domain.ErrInvalid) {
				// Не блокируем более новые PR из-за ошибки одного запроса.
				if s.AutoRetry == nil {
					s.AutoRetry = map[int]time.Time{}
				}
				s.AutoRetry[r.IID] = f.now.Add(10 * time.Minute)
				s.logFor(f.now, r.IID, "TeamPulse", login, "Автоназначение не подтверждено · "+err.Error())
				if retry := gh.RetryAt(); retry.After(f.now) {
					meta := f.meta
					meta.RetryAt = retry
					if e := a.Store.SavePulls(context.WithoutCancel(ctx), p.ID, nil, meta); e != nil {
						return nil, e
					}
				}
			}
			return nil, err
		}
		entries = append(entries, entry)
		if gh != nil {
			// Одна публикация и одна задача сверки на версию аренды.
			// Запись в журнал изменит generation и запустит следующий проход.
			break
		}
		w := f.People[login]
		w.Active++
		w.Load += r.Size.Units
	}
	return entries, nil
}
