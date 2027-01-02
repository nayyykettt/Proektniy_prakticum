package app

import (
	"context"
	"slices"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/provider"
)

type reviewIntent struct {
	Actor, Old, Target, Reason, Comment string
	At, Due                             time.Time
	Terms                               ReviewPolicy
}

// В течение нескольких секунд после успешного запроса GitHub может
// вернуть более свежую историю, чем наш последний снимок. В этом случае
// допускаем только изменения состава, которые уже подтверждены в журнале.
func (r *FlowRow) matchesSnapshot(pr *domain.Pull) bool {
	if pr == nil || pr.State != "opened" || pr.AuthorLogin != r.pr.AuthorLogin || pr.HeadSHA != r.pr.HeadSHA || pr.Draft != r.pr.Draft || !slices.Equal(pr.RemoteTeams, r.pr.RemoteTeams) || !pr.EventsOK {
		return false
	}
	expected := slices.Clone(r.expectedRemote)
	slices.Sort(expected)
	got := slices.Clone(pr.Remote)
	slices.Sort(got)
	if !slices.Equal(got, expected) {
		return false
	}
	if !r.expectAck {
		return pr.Updated.Equal(r.pr.Updated) && slices.Equal(pr.Events, r.pr.Events)
	}
	decisions := func(events []domain.ReviewEvent) []domain.ReviewEvent {
		return slices.DeleteFunc(slices.Clone(events), func(e domain.ReviewEvent) bool { return e.Kind == "assign" || e.Kind == "remove" })
	}
	return slices.Equal(decisions(pr.Events), decisions(r.pr.Events))
}

// При сбое между запросом и сохранением не считаем его выполненным до
// сверки. Переназначение может быть применено частично (POST без DELETE).
func (s *flowState) resolveIntent(r *FlowRow, now time.Time) {
	pending, ok := s.Pending[r.IID]
	if !ok {
		return
	}
	if !r.pr.EventsOK || !r.pr.Fetched.After(pending.At) {
		r.Confirming = true
		return
	}
	delete(s.Pending, r.IID)
	if pending.Target != "" {
		confirmed := false
		for _, x := range r.Cycles {
			if x.Login != pending.Target || x.Start.Before(pending.At.Truncate(time.Second)) || (!x.active() && !x.done()) {
				continue
			}
			confirmed = true
			x.Terms = pending.Terms
			x.Start = pending.At
			x.Due = pending.Due
			x.Comment = pending.Comment
			x.External = false
			x.UnknownStart = false
			if x.active() {
				kind := "assign"
				if pending.Old != "" {
					kind = "change"
				}
				// Запрос, предварительно распознанный как внешний, получает условия
				// пользователя и ровно одно уведомление.
				s.Jobs = slices.DeleteFunc(s.Jobs, func(j *notice) bool { return j.Cycle == x.ID && !j.Done })
				s.enqueue(x, kind, now)
			}
			s.logFor(now, r.IID, pending.Actor, pending.Target, "GitHub подтвердил назначение @"+pending.Target+" · "+pending.Reason)
			break
		}
		if !confirmed {
			s.logFor(now, r.IID, "GitHub", pending.Target, "Запрос @"+pending.Target+" не применён")
		}
	}
	if pending.Old != "" {
		status := "Снято назначение @"
		if slices.Contains(r.pr.Remote, pending.Old) {
			status = "Назначение осталось активно @"
		}
		s.logFor(now, r.IID, pending.Actor, pending.Old, status+pending.Old)
	}
}

func (f *flowBoard) assign(ctx context.Context, p domain.Project, gh provider.GitHubReviews, q FlowRequest, old *Cycle, user string, stage func() error) (*domain.Assignment, error) {
	r := f.byID[q.IID]
	s := f.state
	if r == nil || r.Confirming || r.State != "opened" || old == nil && r.Tab != "queue" || q.Action == "cancel" && old == nil {
		return nil, invalid("обновите состояние PR")
	}
	if q.Hours < 0 || q.Hours > 720 || len(q.Comment) > 1000 || len(q.Reason) > 1000 {
		return nil, domain.ErrInvalid
	}
	hours := q.Hours
	if hours == 0 {
		hours = s.Policy.Hours
	}
	due := s.Policy.deadline(f.now, hours)
	entry := &domain.Assignment{IID: r.IID, Actor: user, At: f.now, Mode: "local", Before: r.assigned, After: slices.Clone(r.assigned)}
	if old != nil {
		entry.After = slices.DeleteFunc(entry.After, func(k string) bool { return k == old.Login })
	}
	if gh != nil && !p.HasToken {
		return nil, invalid("нужен токен GitHub")
	}
	if gh != nil && f.meta.Authenticated == p.HasToken && f.meta.RetryAt.After(f.now) {
		return nil, quotaWait(f.meta.RetryAt)
	}
	if q.Action == "assign" {
		if r.pr.Draft || !r.pr.FilesOK || !r.pr.EventsOK || old != nil && old.Login == q.Login {
			return nil, invalid("проверьте готовность PR и кандидата")
		}
		allowed := false
		for _, c := range f.rank(r, due) {
			if c.Login == q.Login {
				if c.PreviewOnly {
					return nil, invalid("для назначения подтвердите доступ GitHub и обновите PR")
				}
				if c.Reason != "" && !(c.Full && f.Role == "admin" && strings.TrimSpace(q.Reason) != "") {
					return nil, invalid("%s", c.Reason)
				}
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, domain.ErrInvalid
		}
		entry.After = append(entry.After, q.Login)
	}
	if gh != nil {
		if q.Action == "assign" {
			if err := gh.CheckReviewer(ctx, q.Login, f.meta.Access[q.Login]); err != nil {
				return nil, invalid("%s", err)
			}
		}
		var fresh domain.PullCache
		current, err := gh.RefreshOne(ctx, r.IID, &fresh)
		if err != nil {
			return nil, invalid("%s", err)
		}
		if !r.matchesSnapshot(current) || q.Action == "assign" && !sameReviewFiles(r.pr, current) {
			return nil, invalid("PR изменился в GitHub, обновите очередь")
		}
		// В GitHub меняется только выбранный пользователь. Локальные записи
		// и сторонние запросы не должны добавляться или удаляться заодно.
		after := slices.Clone(current.Remote)
		intent := reviewIntent{Actor: user, At: f.now, Due: due, Comment: q.Comment, Reason: q.Reason, Terms: s.Policy}
		intent.Terms.Hours = hours
		if old != nil {
			intent.Old = old.Login
			after = slices.DeleteFunc(after, func(k string) bool { return k == old.Login })
		}
		if q.Action == "assign" {
			intent.Target = q.Login
			after = append(after, q.Login)
		}
		s.Pending[q.IID] = intent
		if err = stage(); err != nil {
			delete(s.Pending, q.IID)
			return nil, err
		}
		if err = gh.Assign(ctx, r.IID, current.Remote, after); err != nil {
			return nil, invalid("GitHub не подтвердил запрос, обновите PR: %s", err)
		}
		delete(s.Pending, q.IID)
		entry.Mode = "provider"
		entry.Before = current.Remote
		entry.After = after
	}
	if old != nil {
		old.Result = "cancelled"
		old.Finished = f.now
		s.logFor(f.now, r.IID, user, old.Login, "Снято назначение @"+old.Login)
		s.enqueue(old, "cancel", f.now)
	}
	if q.Action == "assign" {
		x := s.begin(r, q.Login, f.now, false)
		x.Comment = q.Comment
		x.Due = due
		x.Terms.Hours = hours
		s.logFor(f.now, r.IID, user, q.Login, "Назначен @"+q.Login+" · "+q.Comment+" "+q.Reason)
		kind := "assign"
		if old != nil {
			kind = "change"
		}
		s.enqueue(x, kind, f.now)
	}
	return entry, nil
}

func (s *flowState) confirming(login string) bool {
	for _, v := range s.Pending {
		if login == v.Target {
			return true
		}
	}
	return false
}
