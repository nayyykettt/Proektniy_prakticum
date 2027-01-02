package app

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"teampulse/internal/provider"
)

type ImportRow struct {
	Line          int
	Data          Profile
	Action, Error string
}

var loginPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}$`)

func checkProfile(d *Profile) error {
	d.Login = strings.ToLower(strings.TrimSpace(d.Login))
	d.Name = strings.TrimSpace(d.Name)
	d.Team = strings.TrimSpace(d.Team)
	d.Telegram = strings.TrimSpace(d.Telegram)
	d.User = strings.TrimSpace(d.User)
	if len(d.Team) > 200 || len(d.Note) > 2000 || len(d.Telegram) > 100 || strings.ContainsAny(d.Login+d.Name+d.Team+d.Telegram, "\r\n\x00") {
		return invalid("проверьте длину полей и переносы строк")
	}
	if d.Status == "" {
		d.Status = "active"
	}
	if !loginPattern.MatchString(d.Login) || d.Name == "" || len(d.Name) > 200 || strings.ContainsAny(d.Name[:1], "=+-@") {
		return invalid("проверьте имя и GitHub username")
	}
	if d.MaxReviews < 0 || d.MaxReviews > 1000 || d.MaxLoad < 0 || d.MaxLoad > 10000 || math.IsNaN(d.MaxLoad) || math.IsInf(d.MaxLoad, 0) {
		return invalid("некорректные лимиты")
	}
	if !slices.Contains([]string{"active", "vacation", "sick", "trip", "away", "out", "fired"}, d.Status) {
		return invalid("неизвестный статус")
	}
	if d.Status == "active" || d.Status == "fired" || d.Status == "out" {
		d.From = ""
		d.Until = ""
	}
	for _, v := range []string{d.From, d.Until} {
		if v != "" {
			if _, e := time.Parse(time.DateOnly, v); e != nil {
				return invalid("неверная дата")
			}
		}
	}
	if d.Until != "" && d.From > d.Until {
		return invalid("проверьте период отсутствия")
	}
	if d.Role == "manager" && d.Team == "" {
		return invalid("для менеджера необходимо указать команду")
	}
	if d.Role != "" && d.Role != "manager" && d.Role != "developer" {
		return invalid("неизвестная роль")
	}
	return nil
}
func (s *flowState) updateMember(d Profile, id int64, now time.Time, actor string) {
	m := s.Members[d.Login]
	if m == nil {
		m = &Member{}
		s.Members[d.Login] = m
	}
	if id != 0 {
		m.GitID = id
	}
	if d.Status == "fired" || m.User != "" && !strings.EqualFold(m.User, d.User) {
		if !strings.EqualFold(m.User, d.User) {
			m.UserID = 0
		}
		m.Token, m.Expires = "", time.Time{}
		m.Chat, m.TGUser = 0, 0
	}
	if m.Status != d.Status || m.From != d.From || m.Until != d.Until {
		if n := len(m.Periods); n > 0 && m.Periods[n-1].To.After(now) {
			if !m.Periods[n-1].From.Before(now) {
				m.Periods = m.Periods[:n-1]
			} else {
				m.Periods[n-1].To = now
			}
		}
		if d.Status != "active" {
			start, end := now, now.AddDate(100, 0, 0)
			zone := s.Policy.location()
			if d.From != "" {
				start, _ = time.ParseInLocation(time.DateOnly, d.From, zone)
			}
			if d.Until != "" {
				end, _ = time.ParseInLocation(time.DateOnly, d.Until, zone)
				end = end.AddDate(0, 0, 1)
			}
			m.Periods = append(m.Periods, Absence{start.UTC(), end.UTC()})
		}
	}
	if d.Disabled && !m.Disabled {
		m.DisabledFrom = now
	} else if !d.Disabled && !m.DisabledFrom.IsZero() {
		m.DisabledPeriods = append(m.DisabledPeriods, Absence{m.DisabledFrom, now})
		m.DisabledFrom = time.Time{}
	}
	m.Profile = d
	s.log(now, 0, actor, fmt.Sprintf("@%s · %s %s — %s · лимиты %d / %g · %s · %s", d.Login, d.Status, d.From, d.Until, d.MaxReviews, d.MaxLoad, d.Note, d.Role))
}
func (f *flowBoard) importCSV(ctx context.Context, q FlowRequest, gh provider.GitHubReviews, actor string) error {
	if !utf8.ValidString(q.CSV) {
		return invalid("ожидается UTF-8")
	}
	data := strings.TrimPrefix(q.CSV, "\ufeff")
	first, _, _ := strings.Cut(data, "\n")
	r := csv.NewReader(strings.NewReader(data))
	if strings.Count(first, ";") > strings.Count(first, ",") {
		r.Comma = ';'
	}
	header, err := r.Read()
	if err != nil || len(header) < 3 || strings.Join(header[:3], ",") != "name,github_username,telegram_username" {
		return invalid("используйте заголовок из шаблона")
	}
	allowed := []string{"name", "github_username", "telegram_username", "team", "status", "max_reviews", "max_load"}
	for i, h := range header {
		if !slices.Contains(allowed, h) || slices.Contains(header[:i], h) {
			return invalid("неизвестная или повторная колонка %q", h)
		}
	}
	seen := map[string]bool{}
	ids := map[int64]string{}
	for k, m := range f.state.Members {
		if m.GitID != 0 {
			ids[m.GitID] = k
		}
	}
	added, updated, skipped, duplicates := 0, 0, 0, 0
	for {
		values, e := r.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			line := len(f.Preview) + 2
			if pe, ok := e.(*csv.ParseError); ok {
				line = pe.StartLine
			}
			f.Preview = append(f.Preview, ImportRow{Line: line, Error: "Проверьте кавычки и количество полей"})
			skipped++
			continue
		}
		line, _ := r.FieldPos(0)
		k := strings.ToLower(strings.TrimSpace(values[1]))
		w := f.People[k]
		d := Profile{Login: k, Status: "active"}
		item := ImportRow{Line: line, Action: "Добавить"}
		if w != nil {
			d = w.Profile
		}
		current := f.state.Members[k]
		if current != nil {
			item.Action = "Обновить"
			if !q.Update {
				item.Action = "Пропустить"
			}
		}
		for j, h := range header {
			v := strings.TrimSpace(values[j])
			if v == "" {
				continue
			}
			switch h {
			case "name":
				d.Name = v
			case "telegram_username":
				d.Telegram = strings.TrimPrefix(v, "'")
			case "team":
				d.Team = strings.TrimPrefix(v, "'")
			case "status":
				d.Status = v
			case "max_reviews":
				d.MaxReviews, e = strconv.Atoi(v)
			case "max_load":
				d.MaxLoad, e = strconv.ParseFloat(v, 64)
			}
			if e != nil {
				item.Error = "Ошибка в " + h
				break
			}
		}
		if err := checkProfile(&d); err != nil {
			item.Error = err.Error()
			d.MaxLoad = 0
		}
		if seen[k] && k != "" {
			duplicates++
			item.Error = "Дубликат"
		}
		seen[k] = true
		if (w != nil && w.Active > 0 && d.Status != w.Status) || (f.state.confirming(d.Login) && d.Status == "fired") {
			item.Error = "Сначала обработайте активные ревью"
		}
		id := f.meta.Access[k]
		if item.Error == "" && item.Action != "Пропустить" {
			if gh != nil && id == 0 && (current == nil || current.GitID == 0) && q.Action == "import" {
				id, err = gh.Account(ctx, k)
				if err != nil {
					item.Error = err.Error()
				}
			}
			if id != 0 {
				switch {
				case current != nil && current.GitID != 0 && current.GitID != id:
					item.Error = "GitHub ID изменился"
				case ids[id] != "" && ids[id] != k:
					item.Error = "GitHub ID уже у @" + ids[id]
					duplicates++
				default:
					ids[id] = k
				}
			}
			if item.Error == "" && q.Action == "import" {
				f.state.updateMember(d, id, f.now, actor)
			}
		}
		item.Data = d
		f.Preview = append(f.Preview, item)
		if item.Error != "" || item.Action == "Пропустить" {
			skipped++
		} else if current == nil {
			added++
		} else {
			updated++
		}
	}
	if len(f.Preview) == 0 {
		return invalid("CSV не содержит данных")
	}
	f.Message = fmt.Sprintf("Новых %d · обновлений %d · пропущено %d · дубликатов %d", added, updated, skipped, duplicates)
	if q.Action == "import" {
		f.state.log(f.now, 0, actor, "Импорт CSV · "+f.Message)
	}
	return nil
}
func (f *flowBoard) member(ctx context.Context, a *App, q FlowRequest, gh provider.GitHubReviews, actor string) error {
	d := q.Member
	if err := checkProfile(&d); err != nil {
		return err
	}
	old := f.People[d.Login]
	if f.Role == "manager" {
		if old == nil || old.Team != f.People[f.Self].Team || d.Status == "fired" || old.Status == "fired" {
			return invalid("нет доступа к профилю")
		}
		copy := old.Profile
		copy.Status, copy.From, copy.Until, copy.Note = d.Status, d.From, d.Until, d.Note
		d = copy
	}
	if f.state.confirming(d.Login) && d.Status == "fired" {
		return invalid("дождитесь сверки назначения с GitHub")
	}
	if old != nil && old.Active > 0 && (d.Status != old.Status || d.Disabled != old.Disabled || d.From != old.From || d.Until != old.Until) && (!q.Keep || d.Status == "fired") {
		return invalid("сначала переназначьте или отмените активные ревью")
	}
	var bindingID int64
	if f.Role == "manager" {
		if existing := f.state.Members[d.Login]; existing != nil {
			bindingID = existing.UserID
		}
	} else if d.User != "" {
		u, _, err := a.Store.UserByLogin(ctx, d.User)
		if err != nil {
			return invalid("пользователь TeamPulse не найден")
		}
		d.User = u.Login
		bindingID = u.ID
		for k, m := range f.state.Members {
			if m.UserID == bindingID && k != d.Login {
				return invalid("пользователь уже привязан")
			}
		}
	}
	m := f.state.Members[d.Login]
	id := f.meta.Access[d.Login]
	if q.Create && old != nil {
		return invalid("профиль уже существует")
	}
	if gh != nil && id == 0 && m == nil {
		var err error
		id, err = gh.Account(ctx, d.Login)
		if err != nil {
			return invalid("%s", err)
		}
	}
	if id != 0 {
		if m != nil && m.GitID != 0 && m.GitID != id {
			return invalid("изменился GitHub ID")
		}
		for k, x := range f.state.Members {
			if x.GitID == id && k != d.Login {
				return invalid("GitHub ID уже привязан к @%s", k)
			}
		}
	}
	if m != nil && m.UserID != bindingID {
		m.Token, m.Expires = "", time.Time{}
		m.Chat, m.TGUser = 0, 0
	}
	f.state.updateMember(d, id, f.now, actor)
	f.state.Members[d.Login].UserID = bindingID
	return nil
}
