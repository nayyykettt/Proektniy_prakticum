package server

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/config"
	"teampulse/internal/domain"
	"teampulse/internal/secure"
	"teampulse/internal/storage"
	"teampulse/internal/testutil"
	"teampulse/internal/zerocracy"
)

type env struct {
	srv  *httptest.Server
	app  *app.App
	repo string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{DBPath: filepath.Join(dir, "db"), ReposDir: filepath.Join(dir, "repos"), AllowLocalRepos: true, MaxCommits: 1000,
		CloneTimeout: time.Minute, WorkdayStart: 9, WorkdayEnd: 19, APIToken: "api-token"}
	store, err := storage.Open(context.Background(), cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	box, _ := secure.NewBox([]byte("server-test-secret-123"))
	a := app.New(cfg, store, box, zerocracy.DefaultPolicy(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	h, err := New(a, NewAuth(a))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(func() { srv.Close(); a.Wait() })

	r := testutil.NewRepo(t)
	now := time.Now()
	for i := range 5 {
		r.Commit(testutil.FakeCommit{Author: "Иван", Email: "ivan@corp.ru", When: now.Add(-time.Duration(i+1) * 24 * time.Hour),
			Message: fmt.Sprintf("feat: step %d #%d", i, i), Files: map[string]string{"main.go": testutil.Lines(5+i, "x"), "main_test.go": testutil.Lines(i+1, "t")}})
	}
	return &env{srv: srv, app: a, repo: r.Dir}
}

func (e *env) api(t *testing.T, method, path, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer api-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestAPIFlow(t *testing.T) {
	e := newEnv(t)
	resp, body := e.api(t, "POST", "/api/projects", fmt.Sprintf(`{"name":"demo","repo_url":%q,"token":"secret-token"}`, e.repo))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(body, "secret-token") || strings.Contains(body, "token_enc") {
		t.Fatal("токен не должен возвращаться через API")
	}
	var p struct{ ID int64 }
	_ = json.Unmarshal([]byte(body), &p)

	resp, body = e.api(t, "POST", fmt.Sprintf("/api/projects/%d/sync?wait=true", p.ID), "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"new_commits":5`) {
		t.Fatalf("sync: %d %s", resp.StatusCode, body)
	}
	resp, body = e.api(t, "GET", fmt.Sprintf("/api/projects/%d/metrics", p.ID), "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"commits":5`) {
		t.Fatalf("metrics: %d %s", resp.StatusCode, body)
	}
	for _, path := range []string{"trends", "recommendations", "contribution", "assignments", "authors", "teams", "reports", "board", "delivery"} {
		if resp, body := e.api(t, "GET", fmt.Sprintf("/api/projects/%d/%s", p.ID, path), ""); resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %d %s", path, resp.StatusCode, body)
		}
	}
	resp, body = e.api(t, "POST", fmt.Sprintf("/api/projects/%d/reports", p.ID), `{"from":"2026-01-01","to":"2027-01-01"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("report: %d %s", resp.StatusCode, body)
	}
	var rep struct{ ID int64 }
	_ = json.Unmarshal([]byte(body), &rep)
	for _, f := range []string{"md", "csv", "json", "html"} {
		resp, body := e.api(t, "GET", fmt.Sprintf("/api/reports/%d?format=%s", rep.ID, f), "")
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "demo") {
			t.Errorf("report %s: %d", f, resp.StatusCode)
		}
	}

	// Ошибки ввода → понятные коды.
	cases := []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/projects/999", "", 404},
		{"GET", "/api/projects/abc", "", 400},
		{"GET", fmt.Sprintf("/api/projects/%d/metrics?from=2026-05-01&to=2026-01-01", p.ID), "", 400},
		{"GET", fmt.Sprintf("/api/projects/%d/metrics?from=01.01.2026", p.ID), "", 400},
		{"GET", fmt.Sprintf("/api/projects/%d/metrics?team=abc", p.ID), "", 400},
		{"GET", fmt.Sprintf("/api/projects/%d/metrics?team=-1", p.ID), "", 400},
		{"POST", "/api/projects", `{"name":"x","repo_url":"ftp://bad"}`, 400},
		{"POST", "/api/projects", `{"name":`, 400},
		{"POST", "/api/projects", `{"unknown":1}`, 400},
		{"POST", "/api/projects", fmt.Sprintf(`{"name":"demo","repo_url":%q}`, e.repo), 409},
		{"GET", fmt.Sprintf("/api/reports/%d?format=pdf", rep.ID), "", 400},
	}
	for _, c := range cases {
		resp, body := e.api(t, c.method, c.path, c.body)
		if resp.StatusCode != c.status || !strings.Contains(body, "error") {
			t.Errorf("%s %s: got %d %s, want %d", c.method, c.path, resp.StatusCode, body, c.status)
		}
	}
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// user — браузер пользователя с собственными cookie.
type user struct {
	t    *testing.T
	e    *env
	c    *http.Client
	csrf string
}

func (e *env) newUser(t *testing.T) *user {
	jar, _ := cookiejar.New(nil)
	return &user{t: t, e: e, c: &http.Client{Jar: jar}}
}

func (u *user) post(path string, form url.Values) (*http.Response, string) {
	u.t.Helper()
	if u.csrf != "" && form.Get("csrf") == "" {
		form.Set("csrf", u.csrf)
	}
	resp, err := u.c.PostForm(u.e.srv.URL+path, form)
	if err != nil {
		u.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if m := csrfRe.FindSubmatch(b); m != nil {
		u.csrf = string(m[1])
	}
	return resp, string(b)
}

func (u *user) get(path string) (*http.Response, string) {
	u.t.Helper()
	resp, err := u.c.Get(u.e.srv.URL + path)
	if err != nil {
		u.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if m := csrfRe.FindSubmatch(b); m != nil {
		u.csrf = string(m[1])
	}
	return resp, string(b)
}

// signup регистрирует пользователя с автоматическим входом.
func (e *env) signup(t *testing.T, login, password string) *user {
	t.Helper()
	u := e.newUser(t)
	resp, body := u.post("/register", url.Values{"login": {login}, "password": {password}, "password_confirm": {password}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Аккаунт создан") {
		t.Fatalf("регистрация %s: %d %s", login, resp.StatusCode, resp.Request.URL)
	}
	if resp.Request.URL.Path != "/" || u.csrf == "" {
		t.Fatalf("автовход %s: %d %s", login, resp.StatusCode, resp.Request.URL)
	}
	return u
}

func TestRegistrationAndLogin(t *testing.T) {
	e := newEnv(t)
	resp, _ := http.Get(e.srv.URL + "/api/projects")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("API без токена: %d", resp.StatusCode)
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	u := e.newUser(t)
	resp, home := u.get("/")
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/" || !strings.Contains(home, "Аналитика командной разработки") ||
		!strings.Contains(home, `href="/login"`) || !strings.Contains(home, `href="/projects"`) || strings.Contains(home, `class="tabs"`) {
		t.Fatalf("гостю должна открыться главная без меню проекта: %d %s", resp.StatusCode, resp.Request.URL)
	}
	if resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Error("нет заголовков безопасности")
	}

	for _, target := range []string{"/projects", "/projects/new", "/projects?section=team", "/projects/1/board?days=84&team=3", "/?section=reports"} {
		resp, body := u.get(target)
		if resp.Request.URL.Path != "/login" || resp.Request.URL.Query().Get("next") != target ||
			!strings.Contains(body, `name="next" value="`+html.EscapeString(target)+`"`) {
			t.Errorf("переход к %s должен сохранить адрес возврата: %s", target, resp.Request.URL)
		}
	}
	for path, want := range map[string][]string{
		"/login":    {"С возвращением", `aria-current="page">Вход</a>`, `href="/register"`, `name="login"`},
		"/register": {"Новый аккаунт", `aria-current="page">Регистрация</a>`, `name="password_confirm"`, "Повторите пароль", `href="/login"`},
	} {
		resp, body := u.get(path)
		for _, unwanted := range []string{"<header", `class="tabs"`, "Разделы проекта", `class="theme"`, "menu-toggle"} {
			if strings.Contains(body, unwanted) {
				t.Errorf("на %s лишняя навигация: %q", path, unwanted)
			}
		}
		for _, w := range want {
			if resp.StatusCode != http.StatusOK || !strings.Contains(body, w) {
				t.Errorf("%s: %d, нет %q", path, resp.StatusCode, w)
			}
		}
	}

	// Ошибки регистрации.
	bad := []struct {
		login, pass, confirm string
		status               int
		msg                  string
	}{
		{"alice", "password-1", "password-2", 400, "пароли не совпадают"},
		{"alice", "short", "short", 400, "пароль — от 8"},
		{"al", "password-1", "password-1", 400, "логин — от 3"},
		{"алиса", "password-1", "password-1", 400, "только латинские"},
		{"alice", "alice", "alice", 400, "пароль"},
	}
	for _, c := range bad {
		resp, body := u.post("/register", url.Values{"login": {c.login}, "password": {c.pass}, "password_confirm": {c.confirm}})
		if resp.StatusCode != c.status || !strings.Contains(body, c.msg) {
			t.Errorf("регистрация %+v: %d, нет %q", c, resp.StatusCode, c.msg)
		}
	}

	// Успешная регистрация сразу открывает проекты и сессию.
	resp, body := u.post("/register", url.Values{"login": {"alice"}, "password": {"password-1"}, "password_confirm": {"password-1"}})
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/" || !strings.Contains(body, "Аккаунт создан") {
		t.Fatalf("после регистрации ожидались проекты: %d %s", resp.StatusCode, resp.Request.URL)
	}
	if resp, page := u.get("/"); resp.Request.URL.Path != "/" || !strings.Contains(page, "Добавить репозиторий") {
		t.Fatal("после регистрации на главной должны быть проекты")
	}
	u.post("/logout", url.Values{})
	resp, body = u.post("/register", url.Values{"login": {"ALICE"}, "password": {"password-1"}, "password_confirm": {"password-1"}})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "уже занят") {
		t.Fatalf("повторный логин: %d", resp.StatusCode)
	}

	resp, _ = u.post("/login", url.Values{"login": {"alice"}, "password": {"wrong-pass"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("неверный пароль: %d", resp.StatusCode)
	}
	resp, _ = u.post("/login", url.Values{"login": {"nobody"}, "password": {"password-1"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("несуществующий логин: %d", resp.StatusCode)
	}
	resp, body = u.post("/login", url.Values{"login": {"alice"}, "password": {"password-1"}, "next": {"/"}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "alice") || !strings.Contains(body, "Добавить репозиторий") {
		t.Fatalf("вход: %d", resp.StatusCode)
	}

	// POST без CSRF отклоняется.
	jarless := u.csrf
	u.csrf = ""
	if resp, _ := u.post("/logout", url.Values{}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("logout without CSRF: %d", resp.StatusCode)
	}
	resp, _ = u.post("/projects", url.Values{"name": {"x"}, "repo_url": {e.repo}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST без CSRF должен отклоняться: %d", resp.StatusCode)
	}
	u.csrf = jarless

	// Open redirect после входа запрещён.
	jar3, _ := cookiejar.New(nil)
	c3 := &http.Client{Jar: jar3, CheckRedirect: noRedirect.CheckRedirect}
	resp, _ = c3.PostForm(e.srv.URL+"/login", url.Values{"login": {"alice"}, "password": {"password-1"}, "next": {"//evil.example"}})
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("open redirect: %q", loc)
	}

	// Выход завершает сессию.
	u.post("/logout", url.Values{})
	if resp, _ := u.get("/projects"); resp.Request.URL.Path != "/login" {
		t.Fatal("после выхода проекты должны требовать вход")
	}
	if resp, page := u.get("/"); resp.Request.URL.Path != "/" || !strings.Contains(page, `class="landing"`) || strings.Contains(page, "alice") {
		t.Fatal("после выхода на главной не должно быть данных пользователя")
	}
}

func TestNewProjectPage(t *testing.T) {
	e := newEnv(t)
	u := e.signup(t, "owner", "password-a")
	resp, body := u.get("/projects/new")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `id="new-project"`) || !strings.Contains(body, `action="/projects"`) {
		t.Fatalf("форма нового проекта: %d", resp.StatusCode)
	}
	resp, body = u.post("/projects", url.Values{
		"name": {"Orbit"}, "repo_url": {e.repo}, "provider": {"t1code"}, "token": {"private-test-token"},
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, `value="Orbit"`) ||
		!strings.Contains(body, `value="t1code" selected`) || !strings.Contains(body, "укажите адрес инстанса") ||
		strings.Contains(body, "private-test-token") {
		t.Errorf("при ошибке должны сохраниться поля проекта, кроме токена, статус %d", resp.StatusCode)
	}
}

func TestProjectsIsolatedBetweenUsers(t *testing.T) {
	e := newEnv(t)
	alice := e.signup(t, "alice", "password-a")
	bob := e.signup(t, "bob", "password-b")

	resp, _ := alice.post("/projects", url.Values{"name": {"secret-repo"}, "repo_url": {e.repo}})
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Request.URL.Path, "/projects/") {
		t.Fatalf("создание через UI: %d %s", resp.StatusCode, resp.Request.URL)
	}
	e.app.Wait()
	alicePath := resp.Request.URL.Path
	rep, err := e.app.GenerateReport(context.Background(), 1, app.DefaultPeriod(30, time.Now()), 0, "manual")
	if err != nil {
		t.Fatal(err)
	}

	if _, body := alice.get("/"); !strings.Contains(body, "secret-repo") {
		t.Fatal("владелец должен видеть свой проект")
	}
	if _, body := bob.get("/"); strings.Contains(body, "secret-repo") {
		t.Fatal("чужой проект виден в списке")
	}
	// Любой доступ к чужому проекту — 404, как будто его нет.
	for _, path := range []string{alicePath, alicePath + "/reports", alicePath + "/settings", fmt.Sprintf("/reports/%d", rep.ID)} {
		if resp, _ := bob.get(path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s чужим пользователем: %d", path, resp.StatusCode)
		}
	}
	for _, path := range []string{alicePath + "/sync", alicePath + "/delete", alicePath + "/settings", alicePath + "/reports"} {
		if resp, _ := bob.post(path, url.Values{"confirm": {"secret-repo"}, "name": {"x"}, "repo_url": {e.repo},
			"from": {"2026-01-01"}, "to": {"2026-02-01"}}); resp.StatusCode != http.StatusNotFound {
			t.Errorf("POST %s чужим пользователем: %d", path, resp.StatusCode)
		}
	}
	if p, err := e.app.Store.GetProject(context.Background(), 1); err != nil || p.Name != "secret-repo" {
		t.Fatalf("чужой пользователь изменил проект: %+v %v", p, err)
	}

	// Тот же репозиторий и название — самостоятельно добавленный проект Боба.
	resp, _ = bob.post("/projects", url.Values{"name": {"secret-repo"}, "repo_url": {e.repo}})
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path == alicePath {
		t.Fatalf("Боб добавляет свой проект: %d %s", resp.StatusCode, resp.Request.URL)
	}
	e.app.Wait()
	if _, body := bob.get("/"); !strings.Contains(body, "secret-repo") || !strings.Contains(body, "1 репозиторий") {
		t.Fatal("Боб должен видеть свой собственный проект")
	}

	// API по cookie-сессии тоже изолирован; сервисный токен видит всё.
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/projects", nil)
	r, _ := bob.c.Do(req)
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	var list []struct{ ID int64 }
	if err := json.Unmarshal(b, &list); err != nil || len(list) != 1 || list[0].ID == 1 {
		t.Fatalf("API список Боба: %s", b)
	}
	req, _ = http.NewRequest("GET", e.srv.URL+"/api/projects/1/metrics", nil)
	if r, _ := bob.c.Do(req); r.StatusCode != http.StatusNotFound {
		t.Fatalf("API метрики чужого проекта: %d", r.StatusCode)
	}
	if _, body := e.api(t, "GET", "/api/projects", ""); strings.Count(body, `"id"`) != 2 {
		t.Fatalf("сервисный токен должен видеть все проекты: %s", body)
	}
}

func TestPagesRender(t *testing.T) {
	e := newEnv(t)
	c := e.signup(t, "owner", "password-o")
	owner, _, _ := e.app.Store.UserByLogin(context.Background(), "owner")
	p, err := e.app.CreateProject(context.Background(), owner.ID, app.ProjectInput{Name: "pages", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Sync(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	authors, _ := e.app.Store.ListAuthors(context.Background(), p.ID)
	rep, _ := e.app.GenerateReport(context.Background(), p.ID, app.DefaultPeriod(30, time.Now()), 0, "manual")

	pages := map[string]string{
		"/":                                 "pages",
		"/projects/1":                       "Коммиты по неделям",
		"/projects/1?days=7&view=analytics": "Выводы",
		"/projects/1?days=7&view=team":      "Активность и принятый вклад",
		"/static/workspace.css":             ".riskpanel",
		"/static/tables.js":                 "dataset.label",
		"/projects/1/authors/" + fmt.Sprint(authors[0].ID): "Мой вклад",
		"/projects/1/reports":                              "Сформировать отчёт",
		"/projects/1/settings":                             "Команды",
		fmt.Sprintf("/reports/%d", rep.ID):                 "Отчёт о производительности",
		"/static/app.css":                                  "--series-1",
		"/static/auth.js":                                  "password_confirm",
		"/static/fonts/onest-cyr.woff2":                    "wOF2",
	}
	for path, want := range pages {
		resp, b := c.get(path)
		if path == "/projects/1" && (strings.Contains(b, "Все метрики и как они считаются") ||
			strings.Contains(b, "Активность и принятый вклад") || strings.Count(b, `class="riskrow"`) > 3) {
			t.Error("обзор содержит лишние разделы или больше трёх рисков")
		}
		if resp.StatusCode != http.StatusOK || !strings.Contains(b, want) {
			t.Errorf("%s: %d, нет %q", path, resp.StatusCode, want)
		}
	}
	for _, path := range []string{"/projects/999", "/projects/1/authors/999", "/reports/999"} {
		resp, _ := c.get(path)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: ожидался 404, got %d", path, resp.StatusCode)
		}
	}
	resp, _ := c.get("/projects/1?from=2026-05-01&to=2026-01-01")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("некорректный период: %d", resp.StatusCode)
	}
	resp, _ = http.Get(e.srv.URL + "/healthz")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("healthz: %d", resp.StatusCode)
	}
}

func TestProjectScoringPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "policy-owner", "password-o")
	other := e.signup(t, "policy-other", "password-u")
	u, _, err := e.app.Store.UserByLogin(ctx, "policy-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "scoring", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.app.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	authors, err := e.app.Store.ListAuthors(ctx, p.ID)
	if err != nil || len(authors) != 1 {
		t.Fatalf("авторы: %v, %v", authors, err)
	}
	team := domain.Team{ProjectID: p.ID, Name: "Backend", MemberIDs: []int64{authors[0].ID}}
	if err = e.app.Store.SaveTeam(ctx, &team); err != nil {
		t.Fatal(err)
	}
	period := app.DefaultPeriod(30, time.Now())
	filter := url.Values{
		"from": {period.From.Format("2006-01-02")}, "to": {period.To.Add(-time.Second).Format("2006-01-02")}, "team": {fmt.Sprint(team.ID)},
	}
	projectURL := fmt.Sprintf("/projects/%d", p.ID)
	resp, body := owner.get(projectURL + "?view=team&" + filter.Encode())
	action := regexp.MustCompile(`action="([^"]+)" class="scoring-form"`).FindStringSubmatch(body)
	if resp.StatusCode != http.StatusOK || len(action) != 2 || !strings.Contains(body, `name="commit_linked" value="1"`) {
		t.Fatalf("панель с общей политикой: %d, %v", resp.StatusCode, action)
	}
	policyURL := html.UnescapeString(action[1])
	form := url.Values{
		"mr_merged": {"10"}, "mr_small_bonus": {"5"}, "mr_small_lines": {"200"},
		"mr_large_penalty": {"-5"}, "mr_large_lines": {"400"}, "mr_no_review_penalty": {"-3"},
		"review": {"3"}, "review_comment": {"1"}, "review_comment_cap": {"5"},
		"issue_closed": {"5"}, "overdue_penalty": {"-2"}, "overdue_days": {"14"},
		"commit_linked": {"4"}, "commit_linked_per_day": {"5"}, "label_points": {"Size::M = 12"},
	}
	if resp, _ = other.post(policyURL, form); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("доступ к чужой политике: %d", resp.StatusCode)
	}
	form.Del("csrf")
	resp, body = owner.post(policyURL, form)
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Query().Get("team") != fmt.Sprint(team.ID) ||
		!strings.Contains(body, "Уже принятые результаты не изменены") || !strings.Contains(body, `name="commit_linked" value="4"`) {
		t.Fatalf("сохранение политики: %d, %s", resp.StatusCode, resp.Request.URL)
	}
	before, err := e.app.Analyze(ctx, p.ID, period, app.Scope{})
	if err != nil || before.Contribution.Total != 0 {
		t.Fatalf("изменение старых ставок не должно начислять баллы за пять коммитов: %+v %v", before.Contribution, err)
	}
	if err := e.app.Store.SetAuthorVerified(ctx, p.ID, authors[0].ID, true); err != nil {
		t.Fatal(err)
	}
	boardURL := projectURL + "/board"
	boardAction := func(action string, v url.Values) {
		t.Helper()
		b, err := e.app.Store.LoadBoard(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		v.Set("action", action)
		v.Set("revision", fmt.Sprint(b.Revision))
		if resp, _ := owner.post(boardURL, v); resp.StatusCode != 200 {
			t.Fatalf("приёмка %s: %d", action, resp.StatusCode)
		}
	}
	aid := fmt.Sprint(authors[0].ID)
	boardAction("card-add", url.Values{"title": {"Результат для архивного отчёта"}, "column": {"1"}, "author": {aid}, "points": {"8"}})
	boardAction("card-approve-plan", url.Values{"card": {"4"}, "author": {aid}})
	boardAction("card-close", url.Values{"card": {"4"}, "column": {"3"}, "title": {"Результат для архивного отчёта"}, "author": {aid}, "confirmed": {"1"}, "evidence_kind": {"artifact"}, "evidence_ref": {"test:archived-result"}, "evidence_note": {"Критерии приёмки выполнены"}})
	resp, _ = owner.post(projectURL+"/reports", filter)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("сохранение отчёта: %d", resp.StatusCode)
	}
	reports, err := e.app.Store.ListReports(ctx, p.ID, 1)
	if err != nil || len(reports) != 1 || reports[0].TeamID != team.ID {
		t.Fatalf("отчёты по команде: %v, %v", reports, err)
	}
	form.Set("label_points", "bug = 10\nBug = 20")
	form.Set("commit_linked", "9")
	resp, body = owner.post(policyURL, form)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "уже указана") ||
		!strings.Contains(body, `name="commit_linked" value="9"`) {
		t.Fatalf("ошибка ввода не возвращает черновик: %d", resp.StatusCode)
	}
	form.Set("label_points", "bug = 10")
	form.Set("commit_linked", "0")
	if resp, _ = owner.post(policyURL, form); resp.StatusCode != http.StatusOK {
		t.Fatalf("отключение начисления: %d", resp.StatusCode)
	}
	saved, _, err := e.app.LoadReport(ctx, reports[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Contribution.Total != 8 || saved.Contribution.Policy.LabelPoints["size::m"] != 12 || saved.Contribution.Policy.CommitLinked != 4 {
		t.Fatalf("отчёт потерял баллы или правила: %+v", saved.Contribution)
	}
	current, err := e.app.Analyze(ctx, p.ID, period, app.Scope{TeamID: team.ID})
	if err != nil || current.Contribution.Total != 8 || current.Contribution.Policy.CommitLinked != 0 || current.Contribution.Policy.LabelPoints["bug"] != 10 {
		t.Fatalf("правила не применены: %v, %v", current, err)
	}
}

func TestReviewUserFlows(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "owner", "password-o")
	u, _, _ := e.app.Store.UserByLogin(ctx, "owner")
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "review", RepoURL: e.repo, Branch: "typo-main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Sync(ctx, p.ID); err == nil {
		t.Fatal("ожидалась ошибка ветки")
	}
	if resp, body := owner.get("/projects/1"); resp.StatusCode != 200 || !strings.Contains(body, `href="/projects/1/settings#source"`) {
		t.Fatal("нет перехода к исправлению ветки")
	}
	_, err = e.app.UpdateProject(ctx, p.ID, app.ProjectInput{Name: "review", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	authors, _ := e.app.Store.ListAuthors(ctx, p.ID)
	team := domain.Team{ProjectID: p.ID, Name: "Backend", MemberIDs: []int64{authors[0].ID}}
	if err := e.app.Store.SaveTeam(ctx, &team); err != nil {
		t.Fatal(err)
	}
	period := app.DefaultPeriod(90, time.Now())
	q := url.Values{"from": {period.From.Format("2006-01-02")}, "to": {period.To.Add(-time.Second).Format("2006-01-02")}, "team": {fmt.Sprint(team.ID)}}
	_, body := owner.get("/projects/1?" + q.Encode())
	link := regexp.MustCompile(`href="([^"]+)"[^>]*>Отчёты</a>`).FindStringSubmatch(body)
	if len(link) != 2 {
		t.Fatal("нет вкладки отчётов")
	}
	reportURL, _ := url.Parse(html.UnescapeString(link[1]))
	if reportURL.Query().Encode() != q.Encode() {
		t.Fatalf("срез потерян: %s", reportURL)
	}
	resp, body := owner.get(reportURL.String())
	if resp.StatusCode != 200 || !strings.Contains(body, `value="`+q.Get("from")+`"`) || !strings.Contains(body, fmt.Sprintf(`value="%d" selected`, team.ID)) {
		t.Fatal("форма отчёта потеряла срез")
	}
	for _, path := range []string{"/projects/1?team=abc", "/projects/1/reports?team=-1"} {
		if resp, _ := owner.get(path); resp.StatusCode != 400 {
			t.Fatalf("%s: ожидался 400, получен %d", path, resp.StatusCode)
		}
	}
	if resp, _ := owner.post("/projects/1/reports", url.Values{"team": {"abc"}}); resp.StatusCode != 400 {
		t.Fatalf("отчёт с неверной командой: %d", resp.StatusCode)
	}
	resp, _ = owner.post("/projects/1/reports", q)
	if resp.StatusCode != 200 || resp.Request.URL.Query().Get("from") != q.Get("from") || resp.Request.URL.Query().Get("team") != q.Get("team") {
		t.Fatal("срез потерян после создания отчёта")
	}
	reports, _ := e.app.Store.ListReports(ctx, p.ID, 10)
	if len(reports) != 1 || !reports[0].From.Equal(period.From) || !reports[0].To.Equal(period.To) || reports[0].TeamID != team.ID {
		t.Fatalf("неверный отчёт: %+v", reports)
	}
	if resp, _ := owner.get("/projects/1/reports?from=bad"); resp.StatusCode != 400 {
		t.Fatalf("неверный период: %d", resp.StatusCode)
	}
	resp, body = owner.get("/projects/1?from=2000-01-01&to=2000-01-02&team=" + fmt.Sprint(team.ID))
	if resp.StatusCode != 200 || !strings.Contains(body, "За выбранный период коммитов нет") || !strings.Contains(body, "Последний загруженный коммит") {
		t.Fatal("нет пояснения пустого периода")
	}
	if !strings.Contains(body, "История до первого наблюдения состава не восстанавливается") {
		t.Fatal("не объяснено, почему история проекта не принадлежит новой команде")
	}
	link = regexp.MustCompile(`href="([^"]+)"[^>]*>Открыть историю проекта \(без фильтра команды\)</a>`).FindStringSubmatch(body)
	if len(link) != 2 {
		t.Fatal("нет перехода к истории всего проекта")
	}
	target, err := url.Parse(html.UnescapeString(link[1]))
	if err != nil || target.Query().Get("team") != "" {
		t.Fatalf("проектная история сохранила фильтр команды: %s %v", target, err)
	}
	resp, body = owner.get(target.String())
	if resp.StatusCode != 200 || strings.Contains(body, "За выбранный период коммитов нет") {
		t.Fatal("переход не показал данные проекта")
	}
	// A real commit during the observed membership interval, in contrast,
	// makes the historical team-filtered jump legitimate.
	at := time.Now().UTC()
	if err := e.app.Store.SaveCommits(ctx, p.ID, []domain.Commit{{SHA: "observed-team-activity", AuthorName: authors[0].Name, AuthorEmail: authors[0].Email, AuthoredAt: at}}); err != nil {
		t.Fatal(err)
	}
	resp, body = owner.get("/projects/1?from=2000-01-01&to=2000-01-02&team=" + fmt.Sprint(team.ID))
	link = regexp.MustCompile(`href="([^"]+)"[^>]*>Показать период с данными</a>`).FindStringSubmatch(body)
	if resp.StatusCode != 200 || len(link) != 2 {
		t.Fatal("нет перехода в наблюдаемый период команды")
	}
	target, err = url.Parse(html.UnescapeString(link[1]))
	if err != nil || target.Query().Get("team") != fmt.Sprint(team.ID) || target.Query().Get("to") != at.Format(time.DateOnly) {
		t.Fatalf("срез/UTC-дата потеряны: %s %v", target, err)
	}
	resp, body = owner.get(target.String())
	if resp.StatusCode != 200 || strings.Contains(body, "За выбранный период коммитов нет") {
		t.Fatal("переход не показал данные команды")
	}
	resp, body = owner.get("/projects/1/settings")
	if resp.StatusCode != 200 || !strings.Contains(body, "источник закреплён") {
		t.Fatal("нет объяснения блокировки источника")
	}
	resp, body = e.api(t, "PUT", "/api/projects/1", fmt.Sprintf(`{"name":"review","repo_url":%q,"branch":"other"}`, e.repo))
	if resp.StatusCode != 409 || !strings.Contains(body, "создайте отдельный проект") {
		t.Fatalf("API разрешил сменить источник: %d %s", resp.StatusCode, body)
	}
}

func TestSharedContribution(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "owner", "password-o")
	u, _, _ := e.app.Store.UserByLogin(ctx, "owner")
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "shared", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store.SaveCommits(ctx, p.ID, []domain.Commit{{SHA: "other", AuthorName: "Private colleague", AuthorEmail: "private@corp", AuthoredAt: time.Now().Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	authors, _ := e.app.Store.ListAuthors(ctx, p.ID)
	var aid int64
	for _, au := range authors {
		if au.Email == "ivan@corp.ru" {
			aid = au.ID
		}
	}
	_, body := owner.get(fmt.Sprintf("/projects/%d/authors/%d?days=90", p.ID, aid))
	link := regexp.MustCompile(`href="([^"]+)"[^>]*>Ссылка на карточку без входа</a>`).FindStringSubmatch(body)
	if len(link) != 2 {
		t.Fatal("нет ссылки на карточку")
	}
	shareURL := html.UnescapeString(link[1])
	guest := e.newUser(t)
	if resp, _ := guest.get(shareURL + "&team=abc"); resp.StatusCode != 200 {
		t.Fatalf("фильтр команды повлиял на карточку автора: %d", resp.StatusCode)
	}
	resp, body := guest.get(shareURL + "&aid=999&team=999")
	if resp.StatusCode != 200 || !strings.Contains(body, "Разработчик: Иван") || !strings.Contains(body, "только просмотр") {
		t.Fatalf("карточка без входа: %d", resp.StatusCode)
	}
	for _, forbidden := range []string{"Private colleague", "private@corp", e.repo, "/settings", "/reports", "/sync", "Ссылка на карточку без входа"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("в карточке раскрыто лишнее: %s", forbidden)
		}
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("нет защиты ссылки от кеширования и referer")
	}
	parsed, _ := url.Parse(shareURL)
	token := parsed.Query().Get("token")
	if resp, _ := guest.get("/api/projects/1?token=" + url.QueryEscape(token)); resp.StatusCode != 401 {
		t.Fatal("ссылка дала доступ к API")
	}
	if resp, _ := guest.post("/shared/contribution?token="+url.QueryEscape(token), url.Values{}); resp.StatusCode != 405 {
		t.Fatal("ссылка разрешила запись")
	}
	for _, bad := range []string{"", token + "bad", e.app.Box.NewSession(fmt.Sprintf("contribution:%d:%d", p.ID, aid), time.Hour), e.app.Box.NewSession(fmt.Sprintf("contribution-v2:%d:%d", p.ID, aid), -time.Minute), e.app.Box.NewSession(fmt.Sprint(u.ID), time.Hour)} {
		resp, unavailable := guest.get("/shared/contribution?token=" + url.QueryEscape(bad))
		if resp.StatusCode != 404 {
			t.Fatalf("неверная ссылка принята: %d", resp.StatusCode)
		}
		if !strings.Contains(unavailable, "Попросите владельца проекта прислать новую") ||
			!strings.Contains(unavailable, "← На главную") || strings.Contains(unavailable, "Private colleague") {
			t.Fatal("гость должен видеть одинаковую безопасную подсказку для недоступной ссылки")
		}
	}
	baseURL, _ := url.Parse(e.srv.URL)
	guest.c.Jar.SetCookies(baseURL, []*http.Cookie{{Name: "tp_session", Value: token, Path: "/"}})
	if resp, _ := guest.get("/api/projects"); resp.StatusCode != 401 {
		t.Fatal("ссылка принята как пользовательская сессия")
	}
}

func TestRequestSecurityBoundaries(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct {
		path, body string
		origin     string
		limit      bool
		want       int
	}{
		{"/api/projects", `{} {}`, "", false, http.StatusBadRequest},
		{"/api/projects", `{}` + strings.Repeat(" ", 1<<20), "", true, http.StatusRequestEntityTooLarge},
		{"/register", "login=reader", "https://unrelated.example.test", false, http.StatusForbidden},
	} {
		req, err := http.NewRequest(http.MethodPost, e.srv.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		if tc.limit {
			req.ContentLength = -1 // exercise the streaming body limit
		}
		req.Header.Set("Authorization", "Bearer api-token")
		req.Header.Set("Content-Type", "application/json")
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want || resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: status=%d, want=%d, cache=%q", tc.path, resp.StatusCode, tc.want, resp.Header.Get("Cache-Control"))
		}
	}
}

func TestProjectPreferences(t *testing.T) {
	e := newEnv(t)
	owner := e.signup(t, "alice", "password-a")
	guest := e.signup(t, "bob", "password-b")
	user, _, err := e.app.Store.UserByLogin(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(t.Context(), user.ID, app.ProjectInput{Name: "Orbit", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/projects/%d/settings/preferences", p.ID)
	colors := url.Values{"group": {"colors"}, "planned": {"#112233"}, "active": {"#abcd22"}, "review": {"#ce4f63"}, "done": {"#112233"}}
	if resp, _ := guest.post(path, colors); resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}
	colors.Del("csrf")
	if resp, _ := owner.post(path, colors); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	colors.Set("active", "red")
	if resp, _ := owner.post(path, colors); resp.StatusCode != 400 {
		t.Fatal(resp.StatusCode)
	}
	if resp, _ := owner.post(path, url.Values{"group": {"messages"}, "assign": {"{{secret}}"}}); resp.StatusCode != 400 {
		t.Fatal(resp.StatusCode)
	}
	text := "PR #{{pr_number}} — {{pr_title}}\n{{project}}"
	if resp, body := owner.post(path, url.Values{"group": {"messages"}, "assign": {text}}); resp.StatusCode != 200 || !strings.Contains(body, text) {
		t.Fatalf("template: %d", resp.StatusCode)
	}
	saved, err := e.app.Store.GetProject(t.Context(), p.ID)
	if err != nil || saved.BoardColors["active"] != "#abcd22" || saved.ReviewMessages["assign"] != text {
		t.Fatal("настройки не сохранились", err)
	}
	if resp, _ := owner.post(path, url.Values{"group": {"messages"}}); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	saved, err = e.app.Store.GetProject(t.Context(), p.ID)
	if err != nil || len(saved.ReviewMessages) != 0 {
		t.Fatal("шаблон не сброшен", err)
	}
}
