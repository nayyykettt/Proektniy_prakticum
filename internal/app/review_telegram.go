package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"teampulse/internal/domain"
)

// Only the encrypted configuration is part of the persisted project state.
// Never expose this struct through flowBoard or a template.
type projectBot struct {
	ID     int64
	Name   string
	Cipher []byte
}

type botClient struct {
	token, name string
}

func defaultBot() botClient {
	return botClient{os.Getenv("TELEGRAM_BOT_TOKEN"), strings.TrimPrefix(os.Getenv("TELEGRAM_BOT_USERNAME"), "@")}
}
func (b botClient) ready() bool { return b.token != "" && botName.MatchString(b.name) }
func (s *flowState) bot() botClient {
	if s.ProjectBot == nil {
		return defaultBot()
	}
	return s.client
}
func (a *App) projectClient(b *projectBot) (botClient, error) {
	if b == nil {
		return defaultBot(), nil
	}
	token, err := a.Box.Decrypt(b.Cipher)
	return botClient{token, b.Name}, err
}

type TelegramSettings struct {
	Name            string
	Custom, Enabled bool
	Linked          int
}

func (a *App) TelegramSettings(ctx context.Context, id int64) (TelegramSettings, error) {
	s := newFlow()
	if _, err := a.Store.ReadFlow(ctx, id, s, false); err != nil {
		return TelegramSettings{}, err
	}
	info := TelegramSettings{Custom: s.ProjectBot != nil, Enabled: s.Policy.Telegram}
	if s.ProjectBot != nil {
		info.Name = s.ProjectBot.Name
	} else if defaultBot().ready() {
		info.Name = defaultBot().name
	}
	for _, m := range s.Members {
		if m.Chat > 0 && m.Chat == m.TGUser && m.Status != "fired" {
			info.Linked++
		}
	}
	return info, nil
}

var botTokenPattern = regexp.MustCompile(`^[1-9][0-9]{0,18}:[A-Za-z0-9_-]{20,128}$`)

func (a *App) ConfigureTelegram(ctx context.Context, id int64, actor, token string, remove bool) error {
	var cfg *projectBot
	if !remove {
		token = strings.TrimSpace(token)
		if !botTokenPattern.MatchString(token) {
			return invalid("проверьте токен от BotFather")
		}
		bot := botClient{token: token}
		var me struct {
			ID       int64
			Username string
			IsBot    bool `json:"is_bot"`
		}
		if !bot.call(ctx, "getMe", nil, &me) || !me.IsBot || !botName.MatchString(me.Username) || !strings.HasPrefix(token, strconv.FormatInt(me.ID, 10)+":") {
			return invalid("Telegram не подтвердил токен. Проверьте токен от BotFather и подключение сервера")
		}
		var hook struct{ URL string }
		if !bot.call(ctx, "getWebhookInfo", nil, &hook) {
			return invalid("не удалось проверить способ получения сообщений Telegram")
		}
		if hook.URL != "" {
			return invalid("у бота активен webhook. Подключите отдельного бота для TeamPulse")
		}
		cipher, err := a.Box.Encrypt(token)
		if err != nil {
			return err
		}
		cfg = &projectBot{ID: me.ID, Name: me.Username, Cipher: cipher}
	}
	s := newFlow()
	v, err := a.Store.ReadFlow(ctx, id, s, true)
	if err != nil {
		return err
	}
	defer a.Store.ReleaseFlow(id, v)
	if remove && s.ProjectBot == nil {
		return invalid("бот проекта не подключён")
	}
	// Token rotation for the same bot preserves verified chats. A different bot
	// must obtain its own private /start before sending any project information.
	if s.ProjectBot == nil || cfg == nil || s.ProjectBot.ID != cfg.ID {
		for _, m := range s.Members {
			m.Chat, m.TGUser, m.Token, m.Expires = 0, 0, "", time.Time{}
		}
		s.BotRetryAt = time.Time{}
	}
	s.ProjectBot = cfg
	text := "Бот проекта отключён"
	if cfg != nil {
		text = "Подключён Telegram @" + cfg.Name
	}
	s.log(time.Now().UTC(), 0, actor, text)
	return a.Store.SaveFlow(ctx, id, v, s, nil)
}

// A bot may serve several projects. Poll its inbox exactly once per pass,
// with a separate update offset for each bot identity.
func (a *App) pollTelegram(ctx context.Context, projects []domain.Project) error {
	configs, err := a.Store.ProjectBots(ctx)
	if err != nil {
		return err
	}
	type inbox struct {
		bot      botClient
		projects []domain.Project
	}
	groups := map[int64]*inbox{}
	var failures []error
	fallback := defaultBot()
	for _, p := range projects {
		bot := fallback
		key := int64(1)
		if raw, ok := configs[p.ID]; ok {
			var cfg projectBot
			if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
				return errors.New("повреждены настройки Telegram")
			}
			bot, err = a.projectClient(&cfg)
			if err != nil {
				failures = append(failures, fmt.Errorf("проект %d: %w", p.ID, err))
				continue
			}
			if bot.token != fallback.token {
				key = -cfg.ID
			}
		}
		if !bot.ready() {
			continue
		}
		if groups[key] == nil {
			groups[key] = &inbox{bot: bot}
		}
		groups[key].projects = append(groups[key].projects, p)
	}
	for key, g := range groups {
		if err := a.pollInbox(ctx, g.projects, g.bot, key); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Only Telegram's sender identity in a private /start may claim a unique,
// unbound profile. Never redirect a confirmed account on a username change.
func (s *flowState) register(m tgMessage, now time.Time) bool {
	name := reviewerLogin(m.From.Username)
	if name == "" || !botName.MatchString(name) || m.Chat.Type != "private" || m.From.ID <= 0 || m.Chat.ID != m.From.ID {
		return false
	}
	var found *Member
	for _, d := range s.Members {
		if d.TGUser == m.From.ID && d.Chat == m.Chat.ID && d.Status != "fired" {
			return true
		}
		if reviewerLogin(d.Telegram) != name || d.Status == "fired" {
			continue
		}
		if found != nil || d.TGUser != 0 || d.Chat != 0 {
			return false
		}
		found = d
	}
	if found == nil {
		return false
	}
	found.Chat, found.TGUser = m.Chat.ID, m.From.ID
	found.Token, found.Expires = "", time.Time{}
	s.log(now, 0, found.Login, "Telegram подключён через /start")
	return true
}
