package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"teampulse/internal/domain"
)

var botName = regexp.MustCompile(`^@?[a-zA-Z0-9_]{1,32}$`)

var telegramClient = http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (b botClient) call(ctx context.Context, method string, input, out any) bool {
	ok, _ := b.request(ctx, method, input, out)
	return ok
}

// Never return transport errors: the Bot API embeds credentials in the URL.
func (b botClient) request(ctx context.Context, method string, input, out any) (bool, time.Duration) {
	if b.token == "" {
		return false, 0
	}
	body, e := json.Marshal(input)
	if e != nil {
		return false, 0
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+b.token+"/"+method, bytes.NewReader(body))
	if e != nil {
		return false, 0
	}
	req.Header.Set("Content-Type", "application/json")

	res, e := telegramClient.Do(req)
	if e != nil {
		return false, 0
	}
	defer res.Body.Close()
	var response struct {
		OK         bool
		Result     json.RawMessage
		Parameters struct {
			RetryAfter int32 `json:"retry_after"`
		}
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&response) != nil {
		return false, 0
	}
	if !response.OK || res.StatusCode < 200 || res.StatusCode >= 300 {
		return false, time.Duration(response.Parameters.RetryAfter) * time.Second
	}
	return out == nil || json.Unmarshal(response.Result, out) == nil, 0
}

func digest(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }
func (s *flowState) link(id int64, k string, now time.Time) (string, error) {
	d := s.Members[k]
	if d == nil || d.Status == "fired" || !s.bot().ready() {
		return "", invalid("сохраните профиль и настройте бота")
	}
	raw := fmt.Sprintf("%d_%s", id, rand.Text())
	d.Token = digest(raw)
	d.Expires = now.Add(15 * time.Minute)
	return "https://t.me/" + s.bot().name + "?start=" + raw, nil
}
func (s *flowState) bind(raw string, chat, user int64, now time.Time) bool {
	if chat <= 0 || user != chat {
		return false
	}
	hash := digest(raw)
	for _, d := range s.Members {
		if d.TGUser == user && d.Token != hash {
			return false
		}
	}
	for k, d := range s.Members {
		if d.Status != "fired" && d.Token == hash && now.Before(d.Expires) {
			d.Chat = chat
			d.TGUser = user
			d.Token = ""
			d.Expires = time.Time{}
			s.log(now, 0, k, "Telegram подключён")
			return true
		}
	}
	return false
}

type notice struct {
	Cycle, Attempts int
	Kind, Recipient string
	Due, Next       time.Time
	Done            bool
}

func (c ReviewPolicy) notify(kind string) bool {
	if !c.Telegram {
		return false
	}
	if strings.HasPrefix(kind, "manager-") {
		return c.NotifyManager
	}
	switch kind {
	case "assign":
		return c.NotifyAssign
	case "change", "cancel":
		return c.NotifyChange
	case "soon":
		return c.NotifySoon
	case "late":
		return c.NotifyLate
	default:
		return true
	}
}

// Explicit recipients supersede the automatic fallback to the reviewer's
// team leads. Recheck membership at delivery in case a team has changed.
func (s *flowState) managersFor(login string) []string {
	var recipients []string
	if strings.TrimSpace(s.Policy.Managers) != "" {
		for _, v := range strings.Split(s.Policy.Managers, ",") {
			if k := reviewerLogin(v); k != "" && k != login && !slices.Contains(recipients, k) {
				recipients = append(recipients, k)
			}
		}
	} else if w := s.Members[login]; w != nil && w.Team != "" {
		for k, m := range s.Members {
			if k != login && m.Team == w.Team && m.Role == "manager" && m.Status != "fired" {
				recipients = append(recipients, k)
			}
		}
	}
	return recipients
}

func (s *flowState) enqueue(x *Cycle, kind string, now time.Time) {
	c := s.Policy
	if !c.Telegram {
		return
	}
	push := func(k, kind string) bool {
		for _, j := range s.Jobs {
			if j.Cycle == x.ID && j.Kind == kind && j.Recipient == k && j.Due.Equal(x.Due) && (kind != "manual" || !j.Done) {
				return false
			}
		}
		s.Jobs = append(s.Jobs, &notice{Cycle: x.ID, Kind: kind, Recipient: k, Due: x.Due, Next: now})
		return true
	}
	if kind != "problem" && c.notify(kind) {
		if !push(x.Login, kind) {
			return
		}
		if d := s.Members[x.Login]; d == nil || d.Chat == 0 || !s.bot().ready() {
			x.Delivery = "Telegram не подключён"
			x.Technical = true
		} else {
			x.Delivery = "В очереди"
		}
	}
	if c.NotifyManager && (kind == "late" || kind == "problem" || x.Delivery == "Telegram не подключён") {
		for _, k := range s.managersFor(x.Login) {
			push(k, "manager-"+kind)
		}
	}
}
func reviewerLogin(k string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(k), "@"))
}

func (s *flowState) schedule(now time.Time) {
	for _, x := range s.Cycles {
		if s.waitingForSync(x.IID) || !x.active() || x.AwaitingDetails {
			continue
		}
		if !now.Before(x.Due) {
			if !x.Late {
				x.Late = true
				x.Verified = x.Verified || x.Delivery == "Отправлено" && !x.Technical
				s.logFor(now, x.IID, "TeamPulse", x.Login, "Истёк срок @"+x.Login)
				s.enqueue(x, "late", now)
			}
		} else if x.Due.Sub(now) <= time.Duration(x.Terms.Reminder)*time.Hour {
			s.enqueue(x, "soon", now)
		}
	}
}
func (j *notice) valid(x *Cycle) bool {
	if j.Kind == "cancel" {
		return x.Result == "cancelled"
	}
	if !x.active() || x.AwaitingDetails || !j.Due.Equal(x.Due) {
		return false
	}
	if x.Late {
		return j.Kind == "late" || j.Kind == "manual" || j.Kind == "manager-late" || j.Kind == "manager-problem"
	}
	return true
}
func (f *flowBoard) deliver(ctx context.Context, id int64, save func() error) error {
	s := f.state
	now := f.now
	if !s.Policy.Telegram || !s.bot().ready() || s.BotRetryAt.After(now) {
		return nil
	}
	dirty := false
	sent := 0
	for _, j := range s.Jobs {
		if j.Done || j.Next.After(now) {
			continue
		}
		x := s.Cycles[j.Cycle-1]
		r := f.byID[x.IID]
		if s.waitingForSync(x.IID) {
			continue
		}
		manager := strings.HasPrefix(j.Kind, "manager-")
		if !j.valid(x) || r == nil || !s.Policy.notify(j.Kind) || manager && !slices.Contains(s.managersFor(x.Login), j.Recipient) {
			j.Done = true
			dirty = true
			continue
		}
		d := s.Members[j.Recipient]
		if d == nil || d.Chat == 0 || d.TGUser != d.Chat || d.Status == "fired" {
			continue
		}
		title := map[string]string{"assign": "🔍 Вам назначено Code Review", "change": "Вам передано Code Review", "cancel": "Назначение отменено", "soon": "⚠️ Напоминание о Code Review", "manual": "Напоминание менеджера", "late": "🔴 Просрочено Code Review", "extended": fmt.Sprintf("✅ Срок продлён на %d ч", x.Terms.Extra), "deadline": "Дедлайн изменён"}[j.Kind]
		if manager {
			title = "Проверьте назначение @" + x.Login + " · " + x.Delivery
			if x.Late {
				title += " · Просрочено"
			}
		}
		repo := f.Name
		if f.GitHub {
			repo = f.Repo
		}
		msg := fmt.Sprintf("%s\n#%d — %s\n%s · @%s", title, r.IID, r.Title, repo, r.Author)
		if r.pr.FilesOK {
			msg += fmt.Sprintf("\nФайлов %d · %s", r.Size.TotalFiles, r.Size.Label)
		}
		if j.Kind == "late" {
			msg += "\nЗавершите проверку или свяжитесь с ответственным менеджером."
		}
		buttons := [][]map[string]string{}
		if strings.HasPrefix(r.URL, "https://") {
			buttons = append(buttons, []map[string]string{{"text": "Открыть PR", "url": r.URL}})
		}
		if !manager && x.active() {
			c := x.Terms
			remaining := s.remaining(x.Login, now, c)
			msg += fmt.Sprintf("\n%s\nСрок %d ч · до %s\nОсталось %.1f ч · продлений %d из %d по %d ч", x.Comment, c.Hours, x.Due.In(c.location()).Format("02.01.2006 15:04 MST"), max(0, x.Due.Sub(now).Hours()), remaining, c.Monthly, c.Extra)
			if remaining == 0 {
				msg += "\nЛимит продлений на этот месяц исчерпан."
			}
			if len(x.Extensions) >= c.PerPR {
				msg += "\nДля этого PR продлений больше нет."
			}
			if now.Before(x.Due) && remaining > 0 && len(x.Extensions) < c.PerPR {
				buttons = append(buttons, []map[string]string{{"text": fmt.Sprintf("Продлить на %d ч", c.Extra), "callback_data": fmt.Sprintf("%d:%d:%d", id, x.ID, x.Due.UnixNano())}})
			}
			buttons = append(buttons, []map[string]string{{"text": "Мои ревью", "callback_data": "reviews"}})
		}
		if pattern := f.messages[j.Kind]; pattern != "" && !manager {
			msg = strings.NewReplacer(
				"{{pr_number}}", strconv.Itoa(r.IID), "{{pr_title}}", r.Title,
				"{{project}}", f.Name, "{{author}}", r.Author, "{{reviewer}}", x.Login,
				"{{deadline}}", x.Due.In(x.Terms.location()).Format("02.01.2006 15:04 MST"), "{{pr_url}}", r.URL,
			).Replace(pattern)
			if len([]rune(msg)) > 4096 {
				msg = string([]rune(msg)[:4095]) + "…"
			}
		}
		ok, retryAfter := s.bot().request(ctx, "sendMessage", map[string]any{"chat_id": d.Chat, "text": msg, "reply_markup": map[string]any{"inline_keyboard": buttons}}, nil)
		j.Attempts++
		j.Done = ok || j.Attempts >= 6
		status := "Отправлено"
		if !ok {
			if !manager {
				x.Technical = true
			}
			status = "Ошибка отправки"
			j.Next = now.Add(max(retryAfter, time.Minute<<(j.Attempts-1)))
			if retryAfter > 0 {
				s.BotRetryAt = now.Add(retryAfter)
			}
			if !manager {
				if j.Kind == "late" {
					x.Verified = false
				}
				s.enqueue(x, "problem", now)
			}
		}
		if !manager {
			x.Delivery = status
		}
		s.logFor(now, x.IID, "Telegram", j.Recipient, status+" · "+j.Kind+" @"+j.Recipient)
		if err := save(); err != nil {
			return err
		}
		dirty = false
		sent++
		if sent >= 5 || retryAfter > 0 {
			break
		}
	}
	if dirty {
		return save()
	}
	return nil
}

type tgPerson struct {
	Username string
	ID       int64
	Type     string
}
type tgMessage struct {
	sourceToken string
	dedicated   bool
	From, Chat  tgPerson
	Text        string
}
type tgUpdate struct {
	Update_ID      int64
	Message        tgMessage
	Callback_Query struct {
		ID, Data string
		From     tgPerson
		Message  tgMessage
	}
}

const replyQueued = "__queued__"

func (a *App) pollInbox(ctx context.Context, projects []domain.Project, bot botClient, key int64) error {
	cursor, e := a.Store.InboxCursor(ctx, key)
	if e != nil {
		return e
	}
	var updates []tgUpdate
	if !bot.call(ctx, "getUpdates", map[string]any{"offset": cursor, "limit": 30, "allowed_updates": []string{"message", "callback_query"}}, &updates) {
		return fmt.Errorf("Telegram getUpdates недоступен")
	}
	for _, u := range updates {
		m, cb := u.Message, u.Callback_Query
		if cb.ID != "" {
			m = cb.Message
			m.From = cb.From
			m.Text = "/reviews"
			bot.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": cb.ID}, nil)
		}
		if m.Chat.Type == "private" && m.From.ID == m.Chat.ID && m.Chat.ID > 0 {
			m.sourceToken = bot.token
			m.dedicated = len(projects) == 1
			reply := ""
			matched := false
			for _, p := range projects {
				text, err := a.botCommand(ctx, p, m, cb.Data)
				if err != nil {
					return err
				}
				if text == replyQueued {
					matched = true
					continue
				}
				if text != "" {
					reply += p.Name + "\n" + text + "\n"
				}
			}
			if reply == "" && !matched {
				reply = "Откройте персональную ссылку из TeamPulse. /reviews · /limits · /stats · /help"
			}
			for runes := []rune(reply); len(runes) > 0; {
				n := min(3500, len(runes))
				if !bot.call(ctx, "sendMessage", map[string]any{"chat_id": m.Chat.ID, "text": string(runes[:n])}, nil) {
					break
				}
				runes = runes[n:]
			}
		}
		if e = a.Store.AdvanceInbox(ctx, key, u.Update_ID+1); e != nil {
			return e
		}
	}
	return nil
}
func (a *App) botCommand(ctx context.Context, p domain.Project, m tgMessage, callback string) (string, error) {
	if m.Chat.Type != "private" || m.From.ID <= 0 || m.From.ID != m.Chat.ID {
		return "", nil
	}
	cmd, raw, _ := strings.Cut(strings.TrimSpace(m.Text), " ")
	var id, n, stamp int64
	if cmd == "/start" && raw != "" && !strings.HasPrefix(raw, strconv.FormatInt(p.ID, 10)+"_") {
		return "", nil
	}
	extend := callback != "" && callback != "reviews"
	if extend {
		if _, err := fmt.Sscanf(callback, "%d:%d:%d", &id, &n, &stamp); err != nil || id != p.ID {
			return "", nil
		}
	}
	s := newFlow()
	write := cmd == "/start" || extend
	v, e := a.Store.ReadFlow(ctx, p.ID, s, write)
	if e != nil {
		return "", e
	}
	if write {
		defer a.Store.ReleaseFlow(p.ID, v)
	}
	s.client, e = a.projectClient(s.ProjectBot)
	if e != nil {
		return "", e
	}
	if m.sourceToken != "" && s.bot().token != m.sourceToken {
		return "", nil
	}
	now := time.Now().UTC()
	if cmd == "/start" {
		if raw == "" {
			if !m.dedicated || s.ProjectBot == nil || !s.register(m, now) {
				return "", nil
			}
		} else if !s.bind(raw, m.Chat.ID, m.From.ID, now) {
			return "", nil
		}
		return "Telegram подключён. /reviews · /limits · /stats · /help", a.Store.SaveFlow(ctx, p.ID, v, s, nil)
	}
	for k, d := range s.Members {
		if d.Chat != m.Chat.ID || d.TGUser != m.From.ID || d.Status == "fired" {
			continue
		}
		if extend {
			if !s.Policy.Telegram {
				return "Уведомления отключены", nil
			}
			if _, err := a.loadBoard(ctx, p, s, now); err != nil {
				return "", err
			}
			if n <= 0 || n > int64(len(s.Cycles)) {
				return "Назначение не найдено", nil
			}
			x := s.Cycles[n-1]
			if x.Login != k || !x.active() || s.waitingForSync(x.IID) {
				return "Продление недоступно", nil
			}
			if s.remaining(k, now, x.Terms) == 0 {
				return "Лимит продлений на этот месяц исчерпан.", nil
			}
			if len(x.Extensions) >= x.Terms.PerPR {
				return "Для этого PR продлений больше нет.", nil
			}
			if err := s.extend(x, k, now, time.Unix(0, stamp)); err != nil {
				return "Продление недоступно или уже применено", nil
			}
			return replyQueued, a.Store.SaveFlow(ctx, p.ID, v, s, nil)
		}
		var board *flowBoard
		if cmd == "/reviews" || cmd == "/stats" {
			board, e = a.loadBoard(ctx, p, s, now)
			if e != nil {
				return "", e
			}
		}
		active, done, late := 0, 0, 0
		var list strings.Builder
		for _, x := range s.Cycles {
			if x.Login == k {
				if x.done() {
					done++
				}
				if x.active() && s.Hidden[x.IID].IsZero() {
					active++
					if s.waitingForSync(x.IID) || x.AwaitingDetails {
						fmt.Fprintf(&list, "#%d · загружается история\n", x.IID)
						continue
					}
					if now.After(x.Due) {
						late++
					}
					if cmd == "/reviews" {
						fmt.Fprintf(&list, "#%d · %s", x.IID, x.Due.In(x.Terms.location()).Format("02.01 15:04 MST"))
						if r := board.byID[x.IID]; r != nil {
							fmt.Fprintf(&list, " · %s", r.Title)
							if strings.HasPrefix(r.URL, "https://") {
								fmt.Fprintf(&list, "\n%s", r.URL)
							}
						}
						list.WriteByte('\n')
					}
				}
			}
		}
		switch cmd {
		case "/reviews":
			return fmt.Sprintf("Активных %d\n%s", active, list.String()), nil
		case "/limits":
			remaining := s.remaining(k, now, s.Policy)
			if remaining == 0 {
				return "Лимит продлений на этот месяц исчерпан.", nil
			}
			return fmt.Sprintf("Продлений осталось %d из %d", remaining, s.Policy.Monthly), nil
		case "/stats":
			return fmt.Sprintf("Активных %d · выполнено %d · просрочено %d", active, done, late), nil
		default:
			return "/start — привязать по ссылке\n/reviews — назначения\n/limits — продления\n/stats — статистика\n/help — справка", nil
		}
	}
	return "", nil
}
