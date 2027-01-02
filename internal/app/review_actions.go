package app

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"teampulse/internal/domain"
)

type FlowRequest struct {
	Enabled                                                                     *bool
	legacy                                                                      bool
	before                                                                      []string
	replace                                                                     string
	View, Action, Login, Reason, Comment, CSV                                   string
	IID, Cycle, Hours, Page                                                     int
	Expected, Due                                                               time.Time
	Member                                                                      Profile
	Policy                                                                      ReviewPolicy
	Create, Update, Keep                                                        bool
	Tab, Search, Author, Reviewer, Language, Complexity, Status, Deadline, Repo string
	Age                                                                         int
}

func (s *flowState) role(userID int64, owner bool) (string, string) {
	role, self := "", ""
	for k, m := range s.Members {
		if userID > 0 && m.UserID == userID && m.Status != "fired" {
			self = k
			role = "developer"
			if m.Role == "manager" && m.Team != "" {
				role = m.Role
			}
		}
	}
	if owner {
		role = "admin"
	}
	return role, self
}
func (a *App) ReviewAccess(ctx context.Context, id int64, userID int64, owner bool) bool {
	if owner {
		return true
	}
	s := newFlow()
	if _, err := a.Store.ReadFlow(ctx, id, s, false); err != nil {
		return false
	}
	role, _ := s.role(userID, false)
	return role != ""
}
func (f *flowBoard) visible(k string) bool {
	switch f.Role {
	case "admin":
		return true
	case "manager":
		return f.People[k] != nil && f.People[k].Team == f.People[f.Self].Team
	default:
		return k == f.Self
	}
}
func (f *flowBoard) page(q FlowRequest) {
	s := f.state
	if f.Role != "admin" {
		if !f.github {
			f.Repo = ""
		}
		if f.Warning != "" {
			f.Warning = "Не все данные синхронизированы. Обратитесь к администратору проекта."
		}
		for k := range f.People {
			if !f.visible(k) {
				delete(f.People, k)
			} else if k != f.Self {
				f.People[k].User = ""
			}
		}
		f.Stats = slices.DeleteFunc(f.Stats, func(x Completion) bool { return !f.visible(x.Login) })
		f.Policy.Managers = ""
	} else if q.View == "settings" || q.View == "" {
		for _, e := range s.Events {
			if e.IID == 0 {
				f.Events = append(f.Events, e)
			}
		}
	}
	if q.View == "analytics" || q.View == "" {
		for _, x := range s.Cycles {
			if f.visible(x.Login) {
				f.ExtensionDates = append(f.ExtensionDates, x.Extensions...)
			}
		}
	} else {
		f.Stats = nil
	}
	if q.View == "settings" {
		f.Webhook = f.Role == "admin" && os.Getenv("GITHUB_WEBHOOK_SECRET") != ""
		f.Rows = nil
		f.Counts = nil
		f.People = nil
		return
	}
	f.Scarce = map[string]int{}
	var rows []*FlowRow
	f.Counts = map[string]int{}
	if q.Tab == "" {
		q.Tab = "queue"
	}
	end := s.Policy.deadline(f.now, s.Policy.Hours)
	if q.Hours > 0 && q.Hours <= 720 {
		end = s.Policy.deadline(f.now, q.Hours)
	}
	f.PlannedDue = end
	for _, r := range f.Rows {
		if r.Tab == "hidden" && f.Role != "admin" {
			continue
		}
		r.Cycles = slices.DeleteFunc(r.Cycles, func(x *Cycle) bool { return !f.visible(x.Login) })
		if f.Role != "admin" {
			if f.Role == "developer" {
				r.Teams = nil
			}
			if r.Tab == "active" && !slices.ContainsFunc(r.Cycles, func(x *Cycle) bool { return x.active() }) {
				continue
			}
			if r.Tab == "done" && !slices.ContainsFunc(r.Cycles, func(x *Cycle) bool { return r.current[x.Login] == x }) {
				continue
			}
			if !f.visible(r.Previous) {
				r.Previous = ""
			}
			if f.Role == "developer" && r.Tab != "active" && r.Tab != "done" {
				continue
			}
		}
		f.Counts[r.Tab]++
		if r.NeedsSync && r.Tab != "hidden" {
			f.Incomplete++
		}
		if q.View == "analytics" && r.Tab == "queue" && !r.NeedsSync && !r.Confirming && f.Role != "developer" {
			eligible := 0
			for _, c := range f.rank(r, end) {
				if c.Reason == "" {
					eligible++
				}
			}
			if eligible < 2 {
				for _, dir := range r.Size.Modules {
					f.Scarce[dir]++
				}
			}
		}
		if q.View == "analytics" || r.Tab != q.Tab || q.IID != 0 && r.IID != q.IID || !contains(fmt.Sprintf("#%d %s", r.IID, r.Title), q.Search) || !contains(r.Author, q.Author) || !contains(f.Repo, q.Repo) || !contains(strings.Join(r.Size.Languages, " "), q.Language) || q.Complexity != "" && q.Complexity != r.Size.Label || f.now.Sub(r.Created).Hours() < float64(q.Age)*24 {
			continue
		}
		if q.Reviewer != "" || q.Deadline != "" || q.Status != "" && r.Tab != "queue" {
			if !slices.ContainsFunc(r.Cycles, func(x *Cycle) bool {
				if (x.AwaitingDetails && (q.Deadline != "" || q.Status == "late" || q.Status == "soon")) || r.Tab == "active" && !x.active() || r.Tab == "done" && r.current[x.Login] != x || !reviewerMatches(x.Login, q.Reviewer) || q.Deadline != "" && x.Due.In(s.Policy.location()).Format(time.DateOnly) != q.Deadline {
					return false
				}
				switch q.Status {
				case "late":
					return !x.Due.After(f.now)
				case "soon":
					return x.Due.After(f.now) && x.Due.Sub(f.now) < 3*time.Hour
				case "extended":
					return len(x.Extensions) > 0
				case "error":
					return x.Delivery == "Ошибка отправки"
				default:
					return q.Status == "" || q.Status == x.Result
				}
			}) {
				continue
			}
		}
		// Only filters that depend on recommendations require ranking
		// off-page PRs. A normal queue request ranks at most one page.
		if r.Tab == "queue" && (q.Status == "yes" || q.Status == "no") {
			r.Choices = f.rank(r, end)
			found := len(r.Choices) > 0 && r.Choices[0].Reason == ""
			if (q.Status == "yes") != found {
				continue
			}
		}
		rows = append(rows, r)
	}
	if q.Tab == "hidden" {
		slices.SortStableFunc(rows, func(a, b *FlowRow) int { return b.HiddenAt.Compare(*a.HiddenAt) })
	}
	if q.Tab == "active" {
		due := func(r *FlowRow) time.Time {
			var t time.Time
			for _, x := range r.Cycles {
				if x.active() && !x.AwaitingDetails && (t.IsZero() || x.Due.Before(t)) {
					t = x.Due
				}
			}
			return t
		}
		slices.SortStableFunc(rows, func(a, b *FlowRow) int {
			left, right := due(a), due(b)
			if left.IsZero() != right.IsZero() {
				if left.IsZero() {
					return 1
				}
				return -1
			}
			return left.Compare(right)
		})
	}
	f.Total = len(rows)
	start := min(max(0, q.Page), len(rows)/25+1) * 25
	start = min(start, len(rows))
	f.Rows = rows[start:min(len(rows), start+25)]
	for _, r := range f.Rows {
		if r.Tab == "queue" || r.Tab == "active" && q.IID != 0 && f.Role != "developer" {
			if r.Choices == nil {
				r.Choices = f.rank(r, end)
			}
			if q.IID == 0 {
				n := 0
				for _, c := range r.Choices {
					if c.Reason == "" {
						n++
					} else if n == 0 && !slices.Contains(r.Reasons, c.Reason) {
						r.Reasons = append(r.Reasons, c.Reason)
					}
				}
				r.Choices = r.Choices[:min(n, s.Policy.Top)]
			}
		}
		if q.View == "list" && q.IID == 0 {
			r.Cycles = slices.DeleteFunc(r.Cycles, func(x *Cycle) bool {
				return !(r.Tab == "active" && x.active() || r.Tab == "done" && r.current[x.Login] == x)
			})
		}
		for _, x := range r.Cycles {
			x.Terms.Managers = ""
			x.CanExtend = s.canExtend(x, f.Self, f.now)
		}
		if q.IID != 0 && f.Role != "developer" {
			r.History = append(r.History, FlowEvent{r.Created, r.Author, "Создан PR", r.IID, ""})
			for _, e := range s.Events {
				if e.IID == r.IID && (f.Role == "admin" || f.visible(e.Subject)) {
					r.History = append(r.History, e)
				}
			}
			for _, e := range r.pr.Events {
				if f.Role != "admin" && (e.Target != "" && !f.visible(e.Target) || isReview(e.Kind) && !f.visible(e.Actor)) {
					continue
				}
				r.History = append(r.History, FlowEvent{e.At, e.Actor, eventTitle(e), r.IID, e.Target})
			}
			slices.SortStableFunc(r.History, func(a, b FlowEvent) int { return a.At.Compare(b.At) })
		}
	}
}
func reviewerMatches(login, q string) bool {
	if strings.HasPrefix(q, "@") {
		return strings.EqualFold(login, strings.TrimPrefix(q, "@"))
	}
	return contains(login, q)
}

func contains(a, b string) bool { return strings.Contains(strings.ToLower(a), strings.ToLower(b)) }

// ReviewFlow is for trusted internal callers. HTTP entrypoints must pass the
// authenticated user ID directly rather than resolving a mutable login.
func (a *App) ReviewFlow(ctx context.Context, p domain.Project, user string, owner bool, q FlowRequest) (*flowBoard, error) {
	u, _, err := a.Store.UserByLogin(ctx, user)
	if err != nil && !owner {
		return nil, domain.ErrNotFound
	}
	if owner && u.ID == 0 {
		u.Login = user
	}
	return a.ReviewFlowForUser(ctx, p, u, owner, q)
}

func (a *App) ReviewFlowForUser(ctx context.Context, p domain.Project, identity domain.User, owner bool, q FlowRequest) (*flowBoard, error) {
	user := identity.Login
	if q.Action != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 105*time.Second)
		defer cancel()
	}
	write := q.Action != "" && q.Action != "preview" && q.Action != "check"
	if write {
		// Check membership before taking the project lock. The role is
		// checked again against the leased snapshot before applying changes.
		if !owner && !a.ReviewAccess(ctx, p.ID, identity.ID, false) {
			return nil, domain.ErrNotFound
		}
		if !a.acquire(p.ID) {
			return nil, domain.ErrSyncActive
		}
		defer a.release(p.ID)
	}
	s := newFlow()
	v, e := a.Store.ReadFlow(ctx, p.ID, s, write)
	if e != nil {
		return nil, e
	}
	if write {
		defer a.Store.ReleaseFlow(p.ID, v)
	}
	role, self := s.role(identity.ID, owner)
	if role == "" {
		return nil, domain.ErrNotFound
	}
	if user == "" {
		user = "API"
	}
	now := time.Now().UTC()
	f, e := a.loadBoard(ctx, p, s, now)
	if e != nil {
		return nil, e
	}
	f.Role, f.Self = role, self
	if q.Action == "" {
		f.page(q)
		return f, nil
	}
	if !owner {
		switch q.Action {
		case "extend", "link":
			if self == "" || q.Login != self {
				return nil, domain.ErrNotFound
			}
		case "member", "assign", "cancel", "remind", "verify":
			if role != "manager" || q.Action != "member" && q.Login != "" && !f.visible(q.Login) {
				return nil, domain.ErrNotFound
			}
		default:
			return nil, domain.ErrNotFound
		}
	}
	if q.Action == "auto_assign" {
		if q.Enabled == nil {
			return nil, invalid("укажите состояние автоназначения")
		}
		return a.setAutoAssign(ctx, p, v, f, user, *q.Enabled)
	}
	if q.Action == "hide" || q.Action == "restore" {
		if err := f.changeVisibility(q, user); err != nil {
			return nil, err
		}
		if err := a.Store.SaveFlow(ctx, p.ID, v, s, nil); err != nil {
			return nil, err
		}
		return &flowBoard{Message: f.Message}, nil
	}
	if !s.Hidden[q.IID].IsZero() {
		return nil, invalid("сначала восстановите PR из скрытых")
	}
	token, e := a.Box.Decrypt(p.TokenEnc)
	if e != nil {
		return nil, e
	}
	gh := a.NewGitHub(p.RepoURL, token)
	if !f.github {
		gh = nil
	}
	if q.legacy {
		r := f.byID[q.IID]
		if r == nil || !slices.Equal(q.before, r.assigned) {
			return nil, invalid("назначения изменились")
		}
		if q.replace != "" {
			for _, c := range r.Cycles {
				if c.active() && c.Login == q.replace {
					q.Cycle = c.ID
				}
			}
			if q.Cycle == 0 {
				return nil, invalid("назначение не найдено")
			}
		}
	}
	var entry *domain.Assignment
	var x *Cycle
	if q.Cycle != 0 {
		if q.Cycle < 1 || q.Cycle > len(s.Cycles) {
			return nil, domain.ErrNotFound
		}
		x = s.Cycles[q.Cycle-1]
		verifyCompleted := q.Action == "verify" && x.done() && !x.UnknownStart && x.Finished.After(x.Due)
		if !x.active() && !verifyCompleted || x.AwaitingDetails || q.Action != "assign" && q.Login != "" && q.Login != x.Login || x.IID != q.IID || f.byID[q.IID] == nil || f.byID[q.IID].Confirming || !f.visible(x.Login) {
			return nil, invalid("назначение уже изменилось")
		}
	}
	switch q.Action {
	case "check":
		f.Message = "GitHub не настроен"
		if gh != nil {
			if e = gh.Collaborators(ctx, &f.meta); e != nil {
				return nil, invalid("%s", e)
			}
			f.Message = "GitHub доступен"
		}
		if s.bot().ready() {
			var me struct{ Username string }
			if !s.bot().call(ctx, "getMe", nil, &me) {
				return nil, invalid("бот недоступен")
			}
			if !strings.EqualFold(me.Username, s.bot().name) {
				return nil, invalid("имя бота не совпадает с владельцем токена")
			}
			f.Message += " · Telegram доступен"
		} else {
			f.Message += " · Telegram не настроен"
		}
	case "policy", "reset":
		if q.Action == "reset" {
			q.Policy = defaultPolicy()
		}
		if e = q.Policy.validate(); e != nil {
			return nil, e
		}
		if q.Policy.Factors == nil {
			q.Policy.Factors = defaultPolicy().Factors
		}
		s.Policy = q.Policy
		s.log(now, 0, user, fmt.Sprintf("Настройки %+v", s.Policy))
	case "member":
		e = f.member(ctx, a, q, gh, user)
	case "preview", "import":
		e = f.importCSV(ctx, q, gh, user)
	case "link":
		f.Link, e = s.link(p.ID, q.Login, now)
		if e == nil {
			s.log(now, 0, user, "Создана ссылка Telegram @"+q.Login)
		}
	case "assign", "cancel":
		stage := func() error { return a.Store.StageReview(ctx, p.ID, v, s, q.IID) }
		entry, e = f.assign(ctx, p, gh, q, x, user, stage)
		if e != nil && gh != nil && f.byID[q.IID] != nil {
			a.Log.Warn("GitHub review request", "project", p.ID, "iid", q.IID, "err", e)
			s.log(now, q.IID, user, "Назначение не подтверждено · "+e.Error())
			if err := a.Store.SaveFlow(context.WithoutCancel(ctx), p.ID, v, s, nil); err != nil {
				return nil, err
			}
		}
	case "extend", "deadline", "remind", "verify":
		if x == nil {
			return nil, domain.ErrNotFound
		}
		switch q.Action {
		case "extend":
			if self != q.Login {
				return nil, domain.ErrNotFound
			}
			e = s.extend(x, q.Login, now, q.Expected)
		case "deadline":
			if !q.Due.After(now) {
				return nil, invalid("выберите будущую дату")
			}
			s.logFor(now, x.IID, user, x.Login, fmt.Sprintf("Дедлайн %s → %s", x.Due.UTC(), q.Due.UTC()))
			x.Due = q.Due.UTC()
			x.Late = false
			x.Verified = false
			x.Technical = false
			s.enqueue(x, "deadline", now)
		case "remind":
			if s.waitingForSync(x.IID) {
				return nil, invalid("обновите историю PR перед напоминанием")
			}
			s.enqueue(x, "manual", now)
			s.logFor(now, x.IID, user, x.Login, "Запрошено напоминание")
		case "verify":
			if x.Due.After(now) || x.Verified {
				return nil, invalid("проверьте срок и статус просрочки")
			}
			x.Verified = true
			s.logFor(now, x.IID, user, x.Login, "Просрочка подтверждена")
		}
	default:
		return nil, domain.ErrInvalid
	}
	if e != nil {
		return nil, e
	}
	if write {
		if e = a.Store.SaveFlow(context.WithoutCancel(ctx), p.ID, v, s, entry); e != nil {
			return nil, e
		}
		if entry != nil {
			a.cacheAssignment(p.ID, f.snapshot, *entry)
		}
	}
	return &flowBoard{Message: f.Message, Link: f.Link, Preview: f.Preview}, nil
}

// Visibility is local to the project. Keep the provider snapshot and cycle IDs
// intact, including references in Telegram callbacks and the audit history.
func (f *flowBoard) changeVisibility(q FlowRequest, actor string) error {
	s, r := f.state, f.byID[q.IID]
	if f.Role != "admin" || r == nil {
		return domain.ErrNotFound
	}
	if r.Confirming {
		return invalid("дождитесь сверки назначения с GitHub")
	}
	at, hidden := s.Hidden[r.IID]
	if q.Action == "hide" {
		if hidden {
			return invalid("PR уже скрыт")
		}
		if s.Hidden == nil {
			s.Hidden = make(map[int]time.Time)
		}
		s.Hidden[r.IID] = f.now
		s.log(f.now, r.IID, actor, "PR скрыт в TeamPulse")
		f.Message = fmt.Sprintf("PR #%d перемещён в скрытые", r.IID)
		return nil
	}
	if !hidden {
		return invalid("PR уже восстановлен")
	}
	delete(s.Hidden, r.IID)
	// Resume only outstanding timers. A review completed in the meantime
	// will be reconciled against the latest provider data on the next load.
	for _, x := range r.Cycles {
		if !x.active() || x.AwaitingDetails || !x.Due.After(at) {
			continue
		}
		oldDue := x.Due
		x.Due = oldDue.Add(f.now.Sub(at))
		for _, j := range s.Jobs {
			if j.Cycle == x.ID && j.Due.Equal(oldDue) {
				j.Due = x.Due
			}
		}
	}
	s.log(f.now, r.IID, actor, "PR восстановлен в TeamPulse")
	f.Message = fmt.Sprintf("PR #%d восстановлен", r.IID)
	return nil
}
