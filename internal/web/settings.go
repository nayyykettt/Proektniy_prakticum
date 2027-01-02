package web

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

type settingsView struct {
	Colors        []statusColor
	Notifications []notification
	Variables     []string
	Base
	Form     app.ProjectInput
	Telegram app.TelegramSettings
	Authors  []domain.Author
	Teams    []domain.Team
	Members  map[int64]map[int64]bool
}

func (h *Handler) settings(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	h.renderSettings(w, r, p, http.StatusOK, app.ProjectInput{
		Name: p.Name, RepoURL: p.RepoURL, Branch: p.Branch, Provider: p.Provider,
		ProviderURL: p.ProviderURL, ProviderProjectID: p.ProviderProjectID,
	}, "")
}

func (h *Handler) renderSettings(w http.ResponseWriter, r *http.Request, p *domain.Project, status int, form app.ProjectInput, errMsg string) {
	authors, err := h.App.Store.ListAuthors(r.Context(), p.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	teams, err := h.App.Store.ListTeams(r.Context(), p.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	bot, err := h.App.TelegramSettings(r.Context(), p.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	v := settingsView{Colors: statusColors, Notifications: notifications, Variables: messageVariables, Telegram: bot, Base: h.base(r, "Настройки — "+p.Name), Form: form, Authors: authors, Teams: teams,
		Members: map[int64]map[int64]bool{}}
	for _, t := range teams {
		v.Members[t.ID] = map[int64]bool{}
		for _, m := range t.MemberIDs {
			v.Members[t.ID][m] = true
		}
	}
	v.Project, v.Tab, v.Error = p, "settings", errMsg
	v.Links = Filter{}.projectLinks(p.ID)
	h.render(w, r, status, "settings.html", v)
}

func (h *Handler) saveSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	in := formInput(r)
	if _, err := h.App.UpdateProject(r.Context(), p.ID, in); err != nil {
		in.Token = ""
		status, msg := httpx.StatusOf(err)
		h.renderSettings(w, r, p, status, in, msg)
		return
	}
	redirect(w, r, fmt.Sprintf("/projects/%d/settings", p.ID), "saved")
}

func (h *Handler) saveTelegram(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	remove := r.PostFormValue("disconnect") == "yes"
	err := h.App.ConfigureTelegram(r.Context(), p.ID, httpx.User(r).Login, r.PostFormValue("bot_token"), remove)
	if err != nil {
		status, msg := httpx.StatusOf(err)
		h.renderSettings(w, r, p, status, app.ProjectInput{Name: p.Name, RepoURL: p.RepoURL, Branch: p.Branch, Provider: p.Provider, ProviderURL: p.ProviderURL, ProviderProjectID: p.ProviderProjectID}, msg)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/projects/%d/settings?msg=saved#telegram", p.ID), http.StatusSeeOther)
}

func (h *Handler) deleteProject(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	if r.PostFormValue("confirm") != p.Name {
		h.renderSettings(w, r, p, http.StatusBadRequest, app.ProjectInput{Name: p.Name, RepoURL: p.RepoURL, Branch: p.Branch,
			Provider: p.Provider, ProviderURL: p.ProviderURL, ProviderProjectID: p.ProviderProjectID},
			"Для удаления введите точное название проекта.")
		return
	}
	if err := h.App.DeleteProject(r.Context(), p.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, "/", "deleted")
}

func (h *Handler) saveTeam(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	t := domain.Team{ProjectID: p.ID, Name: r.PostFormValue("name")}
	t.ID, _ = strconv.ParseInt(r.PostFormValue("team_id"), 10, 64)
	for _, v := range r.PostForm["members"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			t.MemberIDs = append(t.MemberIDs, id)
		}
	}
	if err := h.App.Store.SaveTeam(r.Context(), &t); err != nil {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/projects/%d/settings", p.ID), "team")
}

func (h *Handler) deleteTeam(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	tid, err := httpx.PathID(r, "tid")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.App.Store.DeleteTeam(r.Context(), p.ID, tid); err != nil {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/projects/%d/settings", p.ID), "team_deleted")
}

func (h *Handler) mergeAuthors(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	dst, _ := strconv.ParseInt(r.PostFormValue("target"), 10, 64)
	src, _ := strconv.ParseInt(r.PostFormValue("source"), 10, 64)
	if err := h.App.Store.MergeAuthors(r.Context(), p.ID, dst, src); err != nil {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/projects/%d/settings", p.ID), "merged")
}

func (h *Handler) verifyAuthor(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	aid, err := httpx.PathID(r, "aid")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	value := r.PostFormValue("verified")
	if value != "true" && value != "false" {
		h.fail(w, r, domain.ErrInvalid)
		return
	}
	if err := h.App.Store.SetAuthorVerified(r.Context(), p.ID, aid, value == "true"); err != nil {
		h.fail(w, r, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/projects/%d/settings?msg=saved#identities", p.ID), http.StatusSeeOther)
}

type statusColor struct{ Key, Title, Default string }

var statusColors = []statusColor{
	{"planned", "В планах", "#95A9B8"}, {"active", "В работе", "#1DAFF7"},
	{"review", "На ревью", "#E3A346"}, {"done", "Готово", "#4FBEA8"},
}

type notification struct{ Key, Title string }

var notifications = []notification{
	{"assign", "Назначение на ревью"}, {"change", "Переназначение"}, {"soon", "Напоминание о сроке"},
	{"manual", "Напоминание менеджера"}, {"late", "Просрочка"}, {"extended", "Продление"},
	{"deadline", "Изменение срока"}, {"cancel", "Отмена назначения"},
}
var messageVariables = []string{"pr_number", "pr_title", "project", "author", "reviewer", "deadline", "pr_url"}
var hexColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

func (h *Handler) savePreferences(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	group := r.PostFormValue("group")
	values := map[string]string{}
	switch group {
	case "colors":
		for _, c := range statusColors {
			v := r.PostFormValue(c.Key)
			if !hexColor.MatchString(v) {
				h.errorPage(w, r, 400, "Укажите цвет в формате #RRGGBB.")
				return
			}
			values[c.Key] = v
		}
	case "messages":
		for _, n := range notifications {
			v := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue(n.Key), "\r\n", "\n"))
			if v == "" {
				continue
			}
			rest := v
			for _, key := range messageVariables {
				rest = strings.ReplaceAll(rest, "{{"+key+"}}", "")
			}
			if strings.Contains(rest, "{{") || strings.Contains(rest, "}}") || utf8.RuneCountInString(v) > 2000 {
				h.errorPage(w, r, 400, "Проверьте переменные и длину сообщения (до 2000 символов).")
				return
			}
			values[n.Key] = v
		}
	default:
		h.errorPage(w, r, 400, "Неизвестный раздел настроек.")
		return
	}
	if err := h.App.Store.SavePreferences(r.Context(), p.ID, group, values); err != nil {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/projects/%d/settings?msg=saved#%s", p.ID, group), "")
}
