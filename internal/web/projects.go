package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/gitparse"
	"teampulse/internal/httpx"
	"teampulse/internal/metrics"
	"teampulse/internal/telemetry"
)

type indexView struct {
	Base
	SectionName, Destination string
	Projects                 []projectCard
	Invitations              []domain.Project
}

type projectCard struct {
	domain.Project
	Platform, Repository string
	Running              bool
	Weeks                []commitBar
}

type commitBar struct {
	Date                time.Time
	Count, X, Top, Left int
}

const catalogWeeks = 14

// Высота столбиков нормируется по самому активному периоду проекта.
func commitBars(start time.Time, counts []int) []commitBar {
	const width, height = 330, 180 // viewBox в index.html
	if len(counts) == 0 {
		return nil
	}
	peak := max(1, slices.Max(counts))
	bars := make([]commitBar, len(counts))
	for i, count := range counts {
		size := height * count / peak
		if count > 0 {
			size = max(4, size)
		}
		top := height - size
		bars[i] = commitBar{
			Date:  start.AddDate(0, 0, 7*i),
			Count: count,
			X:     i * width / len(counts),
			Top:   top,
			Left:  top + min(10, size/2),
		}
	}
	return bars
}

func repositoryLabel(p domain.Project) (string, string) {
	repo := p.RepoURL
	var host string
	if gitparse.IsLocalPath(repo) {
		repo = filepath.Base(strings.TrimPrefix(repo, "file://"))
	} else if u, err := url.Parse(repo); err == nil {
		host = strings.ToLower(u.Hostname())
		repo = strings.Trim(u.Path, "/")
		if repo == "" {
			repo = host
		}
	}
	repo = strings.TrimSuffix(repo, ".git")
	switch {
	case p.Provider == domain.ProviderT1Code:
		return "Т1 Код", repo
	case host == "github.com" || host == "www.github.com":
		return "GitHub", repo
	default:
		return "Git", repo
	}
}

func (h *Handler) index(w http.ResponseWriter, r *http.Request) {
	v := indexView{Base: h.base(r, "Проекты")}
	if err := h.loadCatalog(r.Context(), &v); err != nil {
		h.fail(w, r, err)
		return
	}
	section := r.URL.Query().Get("section")
	if link, ok := projectSections[section]; ok {
		v.Tab, v.SectionName, v.Destination = section, link.name, link.suffix
	}
	h.render(w, r, http.StatusOK, "index.html", v)
}

func (h *Handler) loadCatalog(ctx context.Context, v *indexView) error {
	projects, err := h.App.Store.ListUserProjects(ctx, v.User.ID)
	if err != nil {
		return err
	}
	v.Invitations, err = h.App.Store.ReviewInvitations(ctx, v.User)
	if err != nil || len(projects) == 0 {
		return err
	}
	start := metrics.WeekStart(time.Now()).AddDate(0, 0, -7*(catalogWeeks-1))
	activity, err := h.App.Store.UserCommitWeeks(ctx, v.User.ID, start, catalogWeeks)
	if err != nil {
		return err
	}
	v.Projects = make([]projectCard, len(projects))
	for i, p := range projects {
		card := &v.Projects[i]
		card.Project = p
		card.Platform, card.Repository = repositoryLabel(p)
		card.Running = h.App.IsRunning(p.ID)
		card.Weeks = commitBars(start, activity[p.ID])
		v.Refresh = v.Refresh || card.Running
	}
	return nil
}

var projectSections = map[string]struct{ name, suffix string }{
	"overview":  {"Обзор", ""},
	"analytics": {"Аналитика", "?view=analytics"},
	"team":      {"Команда", "?view=team"},
	"graph":     {"Граф PR", "/graph"},
	"board":     {"Доска", "/board"},
	"reports":   {"Отчёты", "/reports"},
	"delivery":  {"Журнал поставки", "/delivery"},
	"agents":    {"Разработка с ИИ", "?view=analytics#agents"},
	"settings":  {"Настройки", "/settings"},
}

func (h *Handler) newProject(w http.ResponseWriter, r *http.Request) {
	h.renderNewProject(w, r, http.StatusOK, app.ProjectInput{}, "")
}

func (h *Handler) renderNewProject(w http.ResponseWriter, r *http.Request, status int, form app.ProjectInput, errMsg string) {
	base := h.base(r, "Новый проект")
	base.Error = errMsg
	h.render(w, r, status, "new_project.html", struct {
		Base
		Form app.ProjectInput
	}{base, form})
}

func formInput(r *http.Request) app.ProjectInput {
	return app.ProjectInput{
		Name: r.PostFormValue("name"), RepoURL: r.PostFormValue("repo_url"), Branch: r.PostFormValue("branch"),
		Provider: r.PostFormValue("provider"), ProviderURL: r.PostFormValue("provider_url"),
		ProviderProjectID: r.PostFormValue("provider_project_id"), Token: r.PostFormValue("token"),
		ClearToken: r.PostFormValue("clear_token") == "on",
	}
}

func (h *Handler) createProject(w http.ResponseWriter, r *http.Request) {
	in := formInput(r)
	p, err := h.App.CreateProject(r.Context(), httpx.User(r).ID, in)
	if err != nil {
		in.Token = "" // токен не возвращаем в форму
		status, msg := httpx.StatusOf(err)
		h.renderNewProject(w, r, status, in, msg)
		return
	}
	if err := h.App.SyncAsyncRequest(p.ID, telemetry.RequestID(r.Context())); err != nil && !errors.Is(err, domain.ErrSyncActive) {
		h.fail(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("/projects/%d", p.ID), "created")
}

func (h *Handler) sync(w http.ResponseWriter, r *http.Request) {
	p, ok := h.project(w, r)
	if !ok {
		return
	}
	if err := h.App.SyncAsyncRequest(p.ID, telemetry.RequestID(r.Context())); err != nil && !errors.Is(err, domain.ErrSyncActive) {
		h.fail(w, r, err)
		return
	}
	back := fmt.Sprintf("/projects/%d", p.ID)
	if b := r.PostFormValue("back"); b != "" {
		back = httpx.SafeNext(b)
	}
	redirect(w, r, back, "sync")
}
