// Package web — серверный рендеринг интерфейса (html/template + Chart.js).
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"strings"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static/*.* static/fonts/*.woff2
var staticFS embed.FS

// Handler — обработчики страниц.
type Handler struct {
	App   *app.App
	Auth  *httpx.Auth
	pages map[string]*template.Template
}

// New разбирает шаблоны (ошибка шаблона — ошибка старта, а не рантайма).
func New(a *app.App, auth *httpx.Auth) (*Handler, error) {
	h := &Handler{App: a, Auth: auth, pages: map[string]*template.Template{}}
	names, err := fs.Glob(templatesFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		name := strings.TrimPrefix(n, "templates/")
		if name == "layout.html" {
			continue
		}
		t, err := template.New(name).Funcs(funcs).ParseFS(templatesFS, "templates/layout.html", n)
		if err != nil {
			return nil, fmt.Errorf("шаблон %s: %w", name, err)
		}
		h.pages[name] = t
	}
	return h, nil
}

// Register подключает маршруты страниц.
func (h *Handler) Register(mux *http.ServeMux) {
	registerPWA(mux)
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))
	mux.HandleFunc("GET /home", h.home)
	mux.HandleFunc("GET /login", h.loginPage)
	mux.HandleFunc("GET /oauth/{provider}", h.oauthStart)
	mux.HandleFunc("GET /oauth/{provider}/callback", h.oauthCallback)
	mux.HandleFunc("POST /login", h.login)
	mux.HandleFunc("GET /register", h.registerPage)
	mux.HandleFunc("POST /register", h.register)
	mux.Handle("POST /logout", h.Auth.Web(http.HandlerFunc(h.logout)))
	mux.Handle("GET /account", h.Auth.Web(http.HandlerFunc(h.account)))
	mux.Handle("POST /account/delete", h.Auth.Web(http.HandlerFunc(h.deleteAccount)))
	mux.HandleFunc("GET /shared/contribution", h.sharedContribution)

	// Каждая страница с {id} или {rid} проверяет, что проект принадлежит пользователю.
	page := func(pattern string, fn http.HandlerFunc) {
		mux.Handle(pattern, h.Auth.Web(h.owned(fn)))
	}
	projects := h.Auth.Web(http.HandlerFunc(h.index))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("section") || h.Auth.LoggedIn(r) {
			projects.ServeHTTP(w, r)
			return
		}
		h.home(w, r)
	})
	mux.Handle("GET /projects", projects)
	page("GET /projects/new", h.newProject)
	page("POST /projects", h.createProject)
	page("GET /projects/{id}", h.dashboard)
	mux.Handle("GET /projects/{id}/reviews", h.Auth.Web(http.HandlerFunc(h.reviewPage)))
	page("GET /projects/{id}/graph", h.graph)
	page("GET /projects/{id}/board", h.board)
	page("GET /projects/{id}/delivery", h.delivery)
	page("POST /projects/{id}/delivery", h.updateDelivery)
	page("POST /projects/{id}/board", h.updateBoard)
	page("POST /projects/{id}/scoring", h.saveScoring)
	page("POST /projects/{id}/scoring/correct", h.correctScoring)
	page("POST /projects/{id}/sync", h.sync)
	page("GET /projects/{id}/authors/{aid}", h.author)
	page("GET /projects/{id}/reports", h.reports)
	page("POST /projects/{id}/reports", h.createReport)
	page("GET /reports/{rid}", h.report)
	page("GET /projects/{id}/settings", h.settings)
	page("POST /projects/{id}/settings", h.saveSettings)
	page("POST /projects/{id}/settings/preferences", h.savePreferences)
	page("POST /projects/{id}/settings/telegram", h.saveTelegram)
	page("POST /projects/{id}/delete", h.deleteProject)
	page("POST /projects/{id}/teams", h.saveTeam)
	page("POST /projects/{id}/teams/{tid}/delete", h.deleteTeam)
	page("POST /projects/{id}/authors/merge", h.mergeAuthors)
	page("POST /projects/{id}/authors/{aid}/verify", h.verifyAuthor)
}

func (h *Handler) home(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, http.StatusOK, "home.html", struct {
		Base
		SignedIn bool
	}{
		Base:     Base{Title: "Аналитика командной разработки"},
		SignedIn: r.URL.Path == "/home" && h.Auth.LoggedIn(r),
	})
}

// assetVersions — короткий хеш содержимого каждого статического файла. Ссылки вида
// /static/app.css?v=<хеш> меняются при каждой правке, поэтому браузер не держит устаревший кэш.
var assetVersions = func() map[string]string {
	m := map[string]string{}
	_ = fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := staticFS.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		m[strings.TrimPrefix(p, "static/")] = hex.EncodeToString(sum[:4])
		return nil
	})
	return m
}()

// asset возвращает URL статического файла с версией по содержимому.
func asset(name string) string {
	if v, ok := assetVersions[name]; ok {
		return "/static/" + name + "?v=" + v
	}
	return "/static/" + name
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) owned(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := httpx.CheckAccess(r, h.App); err != nil {
			h.fail(w, r, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Base — общие данные всех страниц.
type Base struct {
	Title      string
	User       domain.User
	CSRF       string
	Flash      string
	Error      string
	Project    *domain.Project
	Tab        string
	Refresh    bool // автообновление страницы во время синхронизации
	Links      projectLinks
	CurrentURL string
	Shared     bool
}

func (h *Handler) base(r *http.Request, title string) Base {
	return Base{
		Title: title, User: httpx.User(r),
		CSRF: h.Auth.CSRFToken(r), Flash: flashes[r.URL.Query().Get("msg")], CurrentURL: r.URL.RequestURI(),
	}
}

// Сообщения об успехе передаются кодом, а не текстом — ничего не отражается из URL.
var flashes = map[string]string{
	"created": "Проект создан. Запущена первая синхронизация.", "sync": "Синхронизация запущена.",
	"saved": "Изменения сохранены.", "deleted": "Проект удалён.", "report": "Отчёт сформирован.",
	"team": "Команда сохранена.", "team_deleted": "Команда удалена.", "merged": "Авторы объединены.",
	"account_deleted": "Аккаунт удалён.",
	"registered":      "Аккаунт создан. Добавьте первый проект.",
	"scoring":         "Новая версия правил сохранена. Уже принятые результаты не изменены.",
	"score_corrected": "Поправка добавлена в журнал. Исходное начисление сохранено.",
	"board_saved":     "Доска обновлена.",
	"board_closed":    "Задание закрыто.",
	"board_awarded":   "Задание закрыто, баллы начислены.",
}

func (h *Handler) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	t, ok := h.pages[name]
	if !ok {
		http.Error(w, "шаблон не найден", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		h.App.Log.Error("рендеринг шаблона", "page", name, "err", err)
		http.Error(w, "Ошибка отображения страницы", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (h *Handler) errorPage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	b := h.base(r, "Ошибка")
	b.Error = msg
	h.render(w, r, status, "error.html", struct {
		Base
		UnavailableContribution bool
	}{b, b.User.ID == 0 && status == http.StatusNotFound && r.URL.Path == "/shared/contribution"})
}

// fail показывает ошибку прикладного слоя пользователю.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, msg := httpx.StatusOf(err)
	if status >= 500 {
		h.App.Log.Error("ошибка страницы", "route", r.Pattern, "request_id", w.Header().Get("X-Request-ID"), "err", err)
	}
	h.errorPage(w, r, status, msg)
}

func (h *Handler) project(w http.ResponseWriter, r *http.Request) (*domain.Project, bool) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, r, err)
		return nil, false
	}
	p, err := h.App.Store.GetProject(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return nil, false
	}
	return &p, true
}

func redirect(w http.ResponseWriter, r *http.Request, path, msg string) {
	if msg != "" {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + "msg=" + msg
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}
