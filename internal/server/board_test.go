package server

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/zerocracy"
)

func TestProjectBoard(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "board-owner", "owner-password")
	other := e.signup(t, "board-other", "other-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "board-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "Доска проекта", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/projects/%d/board?days=7", p.ID)
	load := func() domain.Board {
		t.Helper()
		b, err := e.app.Store.LoadBoard(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	change := func(action string, values url.Values) {
		t.Helper()
		values.Set("action", action)
		values.Set("revision", fmt.Sprint(load().Revision))
		resp, body := owner.post(path, values)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Доска обновлена") {
			t.Fatalf("%s: %d, %s", action, resp.StatusCode, resp.Request.URL)
		}
	}
	resp, body := owner.get(path)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `aria-current="page">Доска`) ||
		!strings.Contains(body, "К выполнению") || len(load().Columns) != 3 {
		t.Fatalf("пустая доска: %d", resp.StatusCode)
	}
	if resp, _ := other.get(path); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("чтение чужой доски: %d", resp.StatusCode)
	}
	if resp, _ := other.post(path, url.Values{"action": {"column-add"}, "title": {"Чужой столбец"}, "revision": {"0"}}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("запись в чужую доску: %d", resp.StatusCode)
	}
	change("column-add", url.Values{"title": {"На проверке"}})
	change("column-edit", url.Values{"column": {"4"}, "title": {"Ревью"}})
	change("card-add", url.Values{"column": {"1"}, "title": {"Первая"}})
	change("card-add", url.Values{"column": {"4"}, "title": {"Вторая"}})
	change("card-move", url.Values{"card": {"5"}, "column": {"4"}, "before": {"6"}})
	change("card-move", url.Values{"card": {"5"}, "column": {"4"}})
	if got := load().Columns[3].Cards; len(got) != 2 || got[0].ID != 6 || got[1].ID != 5 {
		t.Fatalf("порядок карточек: %+v", got)
	}
	change("card-edit", url.Values{"card": {"5"}, "column": {"2"}, "title": {"Исправлено"}, "description": {"<script>"}})
	_, body = owner.get(path)
	if !strings.Contains(body, "&lt;script&gt;") || strings.Contains(body, "<script>") {
		t.Fatal("HTML внутри карточки должен экранироваться")
	}
	if resp, _ := owner.post(path, url.Values{"action": {"column-delete"}, "column": {"4"}, "revision": {fmt.Sprint(load().Revision)}}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("занятый столбец без места для переноса: %d", resp.StatusCode)
	}
	stale := load().Revision
	change("column-delete", url.Values{"column": {"4"}, "move_to": {"2"}})
	if resp, _ := owner.post(path, url.Values{"action": {"card-delete"}, "card": {"5"}, "revision": {fmt.Sprint(stale)}}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("запись из старой вкладки: %d", resp.StatusCode)
	}
	got := load()
	if len(got.Columns) != 3 || len(got.Columns[1].Cards) != 2 || got.Columns[1].Cards[0].Title != "Исправлено" || got.Columns[1].Cards[1].ID != 6 {
		t.Fatalf("удаление столбца должно сохранить карточки: %+v", got)
	}
	if resp, _ := owner.post(path, url.Values{"action": {"card-delete"}, "card": {"5"}, "revision": {fmt.Sprint(load().Revision)}}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("утверждённая карточка должна остаться: %d", resp.StatusCode)
	}
}

func TestBoardTaskAward(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "award-owner", "owner-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "award-owner")
	if err != nil {
		t.Fatal(err)
	}
	project := func(name string) int64 {
		t.Helper()
		p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: name, RepoURL: e.repo})
		if err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	projectID, foreignID := project("Задания с оценкой"), project("Другой репозиторий")
	authored := time.Now().AddDate(-1, 0, 0)
	local := []domain.Commit{
		{SHA: "one", AuthorName: "Алиса", AuthorEmail: "alice@example.test", AuthoredAt: authored},
		{SHA: "two", AuthorName: "Борис", AuthorEmail: "boris@example.test", AuthoredAt: authored},
	}
	foreign := []domain.Commit{{SHA: "three", AuthorName: "Внешний автор", AuthoredAt: authored}}
	if err := e.app.Store.SaveCommits(ctx, projectID, local); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store.SaveCommits(ctx, foreignID, foreign); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store.SetAuthorVerified(ctx, projectID, local[0].AuthorID, true); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/projects/%d/board", projectID)
	load := func() domain.Board {
		t.Helper()
		b, err := e.app.Store.LoadBoard(ctx, projectID)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	change := func(status int, form url.Values) string {
		t.Helper()
		form.Set("revision", fmt.Sprint(load().Revision))
		resp, body := owner.post(path, form)
		if resp.StatusCode != status {
			t.Fatalf("%s: статус %d, ожидался %d", form.Get("action"), resp.StatusCode, status)
		}
		return body
	}
	change(http.StatusBadRequest, url.Values{"action": {"card-add"}, "column": {"1"}, "title": {"Ошибка"}, "points": {"-1"}})
	created := change(http.StatusOK, url.Values{"action": {"card-add"}, "column": {"1"}, "title": {"Проверить импорт"}, "points": {"15"}, "credit_role": {"testing"}})
	if !strings.Contains(created, `class="board-card-weight" aria-label="Цена: 15 баллов">15<span class="weight-plus" aria-hidden="true">+</span>`) {
		t.Fatal("открытая карточка не показывает цену")
	}
	change(http.StatusOK, url.Values{"action": {"card-approve-plan"}, "card": {"4"}, "author": {fmt.Sprint(local[0].AuthorID)}, "points": {"15"}})
	closeForm := url.Values{"action": {"card-close"}, "card": {"4"}, "column": {"3"}, "title": {"Проверить импорт"}, "points": {"20"}}
	change(http.StatusConflict, closeForm)
	closeForm.Set("points", "15")
	closeForm.Set("author", fmt.Sprint(foreign[0].AuthorID))
	change(http.StatusConflict, closeForm)
	closeForm.Set("author", fmt.Sprint(local[0].AuthorID))
	change(http.StatusBadRequest, closeForm) // no acceptance evidence
	change(http.StatusOK, url.Values{"action": {"card-propose-plan"}, "card": {"4"}, "new_author": {fmt.Sprint(local[0].AuthorID)}, "new_points": {"20"}, "reason": {"Уточнён объём работы"}})
	change(http.StatusBadRequest, url.Values{"action": {"card-confirm-plan"}, "card": {"4"}})
	change(http.StatusOK, url.Values{"action": {"card-confirm-plan"}, "card": {"4"}, "confirmed": {"1"}})
	change(http.StatusOK, url.Values{"action": {"card-propose-plan"}, "card": {"4"}, "new_author": {fmt.Sprint(local[0].AuthorID)}, "new_points": {"25"}, "reason": {"Отклоняемое изменение"}})
	change(http.StatusOK, url.Values{"action": {"card-reject-plan"}, "card": {"4"}, "confirmed": {"1"}})
	afterReject := load()
	if c := afterReject.Card(4); c.Points != 20 || c.PlanVersion != 2 || c.PendingPlan != nil || c.RejectedPlan == nil {
		t.Fatalf("отклонённое изменение не должно переписывать утверждённый план: %+v", c)
	}

	closeForm.Set("points", "20")
	closeForm.Set("confirmed", "1")
	closeForm.Set("evidence_kind", "artifact")
	closeForm.Set("evidence_ref", "docs:import-check")
	closeForm.Set("evidence_note", "Отчёт принят по критериям импорта")
	body := change(http.StatusOK, closeForm)
	if !strings.Contains(body, `aria-label="Начислено 20 баллов · Алиса">20<span class="weight-plus" aria-hidden="true">+</span><span class="weight-author"> · Алиса</span>`) || !strings.Contains(body, "Задание закрыто, баллы начислены") {
		t.Fatal("доска не показывает начисление")
	}
	change(http.StatusConflict, closeForm)
	change(http.StatusOK, url.Values{"action": {"card-edit"}, "card": {"4"}, "column": {"3"}, "title": {"Переименовано"}, "points": {"100"}})
	if card := load().Columns[2].Cards[0]; !card.Closed || card.Points != 20 {
		t.Fatalf("цена закрытого задания изменилась: %+v", card)
	}
	change(http.StatusOK, url.Values{"action": {"card-delete"}, "card": {"4"}})
	zero := change(http.StatusOK, url.Values{"action": {"card-add"}, "column": {"1"}, "title": {"Памятка"}, "points": {"0"}})
	if strings.Contains(zero, `class="board-card-weight"`) {
		t.Fatal("у карточки с нулевой ценой не должно быть метки веса")
	}
	change(http.StatusOK, url.Values{"action": {"card-approve-plan"}, "card": {"5"}})
	change(http.StatusOK, url.Values{"action": {"card-close"}, "card": {"5"}, "column": {"1"}, "title": {"Памятка"}, "confirmed": {"1"}, "evidence_kind": {"artifact"}, "evidence_ref": {"doc:checklist"}, "evidence_note": {"Памятка принята"}})
	period := app.DefaultPeriod(7, time.Now())
	data, err := e.app.Analyze(ctx, projectID, period, app.Scope{AuthorID: local[0].AuthorID})
	if err != nil {
		t.Fatal(err)
	}
	events := data.Contribution.Events
	if len(events) != 1 || events[0].Kind != zerocracy.KindAccepted || events[0].Points != 20 || events[0].Reason != "Проверить импорт" || events[0].Role != "testing" {
		t.Fatalf("журнал начислений: %+v", events)
	}
	b := load()
	invalid := domain.BoardAward{CardID: 99, AuthorID: foreign[0].AuthorID, Points: 4, ClosedAt: time.Now()}
	if err := e.app.Store.SaveBoard(ctx, projectID, b, &invalid, nil); !errors.Is(err, domain.ErrInvalid) || load().Revision != b.Revision {
		t.Fatalf("начисление вне проекта должно откатить сохранение доски: %v", err)
	}
}

func TestDeliveryJournal(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "delivery-owner", "delivery-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "delivery-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "Поставка", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	people := []domain.Commit{
		{SHA: "worker", AuthorName: "Исполнитель", AuthorEmail: "worker@example.test", AuthoredAt: now.Add(-time.Hour)},
		{SHA: "reviewer", AuthorName: "Ревьюер", AuthorEmail: "reviewer@example.test", AuthoredAt: now.Add(-time.Hour)},
	}
	if err := e.app.Store.SaveCommits(ctx, p.ID, people); err != nil {
		t.Fatal(err)
	}
	dashboard := fmt.Sprintf("/projects/%d", p.ID)
	board, journal := dashboard+"/board", dashboard+"/delivery"
	post := func(path string, form url.Values) {
		t.Helper()
		resp, body := owner.post(path, form)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d %s", path, form.Get("action"), resp.StatusCode, body)
		}
	}
	boardPost := func(form url.Values) {
		t.Helper()
		b, err := e.app.Store.LoadBoard(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		form.Set("revision", fmt.Sprint(b.Revision))
		post(board, form)
	}
	workerID, reviewerID := fmt.Sprint(people[0].AuthorID), fmt.Sprint(people[1].AuthorID)
	boardPost(url.Values{"action": {"card-add"}, "title": {"Доставка"}, "column": {"1"}, "author": {workerID}, "type": {"Функция"}, "size": {"M"}})
	boardPost(url.Values{"action": {"card-move"}, "card": {"4"}, "column": {"2"}})
	boardPost(url.Values{"action": {"card-close"}, "card": {"4"}, "column": {"3"},
		"title": {"Доставка"}, "author": {workerID}, "type": {"Функция"}, "size": {"M"}, "confirmed": {"1"}, "evidence_kind": {"artifact"}, "evidence_ref": {"doc:delivery"}, "evidence_note": {"Принята поставка"}})
	boardPost(url.Values{"action": {"card-delete"}, "card": {"4"}})

	date := func(offset time.Duration) string { return now.Add(offset).Format("2006-01-02T15:04:05") }
	post(journal+"?task=4", url.Values{"action": {"work-add"}, "author": {workerID}, "started": {date(-2 * time.Hour)}, "ended": {date(-time.Hour)}})
	post(journal+"?task=4", url.Values{"action": {"work-verify"}})
	post(journal, url.Values{"action": {"review"}, "ref": {"project!42"}, "author": {workerID}, "reviewer": {reviewerID},
		"ready": {date(-48 * time.Hour)}, "reviewed": {date(-47 * time.Hour)}})
	post(journal, url.Values{"action": {"release"}, "mode": {"agent"}, "tool": {"codex"}, "security": {"failed"}, "risk": {"high"}, "review_minutes": {"0"}, "ref": {"v1&hotfix"}, "author": {workerID},
		"released": {date(-20 * 24 * time.Hour)}, "incident": {date(-18 * 24 * time.Hour)}, "kind": {"regression"}})

	d, err := e.app.Analyze(ctx, p.ID, app.DefaultPeriod(30, now), app.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	if coverage := d.Snapshot.Delivery; coverage.AcceptedCount != 1 || coverage.StartedCount != 1 || coverage.VerifiedEffort != 1 {
		t.Fatalf("delivery coverage: %+v", coverage)
	}
	for key, want := range map[string]float64{"person_hours_per_task": 1, "human_review_median_h": 1, "review_within_day_share": 100, "regression_14_share": 100} {
		if got, ok := d.Snapshot.Summary.Value(key); !ok || got != want {
			t.Errorf("%s = %v (%v), want %v", key, got, ok, want)
		}
	}
	analytics := dashboard + "?view=analytics"
	for path, label := range map[string]string{analytics: "Метрики поставки", journal + "?review=project%2142": "project!42"} {
		resp, body := owner.get(path)
		if path == analytics && (!strings.Contains(body, "Агент · Codex · высокий") || !strings.Contains(body, "безопасность — ошибка")) {
			t.Error("не отображается анализ ИИ")
		}
		if path == analytics && !strings.Contains(body, "1 из 1 · 100.0%") {
			t.Error("не отображается профиль качества")
		}
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, label) {
			t.Errorf("%s: %d, missing %q", path, resp.StatusCode, label)
		}
	}
	team := domain.Team{ProjectID: p.ID, Name: "Delivery", MemberIDs: []int64{people[0].AuthorID}}
	if err := e.app.Store.SaveTeam(ctx, &team); err != nil {
		t.Fatal(err)
	}
	filters := url.Values{"from": {"2026-01-01"}, "to": {"2026-01-31"}, "team": {fmt.Sprint(team.ID)}}
	filtered := journal + "?" + filters.Encode()
	resp, body := owner.get(filtered + "&review=project%2142")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("журнал с фильтрами: %d", resp.StatusCode)
	}
	for key := range filters {
		if !strings.Contains(body, fmt.Sprintf(`type="hidden" name="%s" value="%s"`, key, filters.Get(key))) {
			t.Errorf("форма выбора задачи потеряла %s", key)
		}
	}
	for _, suffix := range []string{"&review=project%2142#reviews", "&change=v1%26hotfix#releases", "#reviews"} {
		if !strings.Contains(html.UnescapeString(body), `href="`+filtered+suffix+`"`) {
			t.Errorf("не найдена ссылка %s%s", filtered, suffix)
		}
	}
}

func TestLinkedIssueOnlyScoredOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "links-owner", "owner-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "links-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "linked", RepoURL: e.repo, Provider: domain.ProviderT1Code, ProviderURL: "http://127.0.0.1:1", ProviderProjectID: "42"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := e.app.Store.SaveIssues(ctx, p.ID, []domain.Issue{{IID: 42, Title: "Задача Т1", State: "closed", AssigneeLogin: "alex", CreatedAt: now.Add(-time.Hour), ClosedAt: &now}, {IID: 43, Title: "Другая задача"}}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/projects/%d/board", p.ID)
	post := func(code int, form url.Values) string {
		t.Helper()
		board, err := e.app.Store.LoadBoard(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		form.Set("revision", fmt.Sprint(board.Revision))
		resp, body := owner.post(path, form)
		if resp.StatusCode != code {
			t.Fatalf("%s: %d", form.Get("action"), resp.StatusCode)
		}
		return body
	}
	link := url.Values{"action": {"issue-link"}, "issue": {"42"}}
	body := post(200, link)
	if !strings.Contains(body, "Т1 Код #42 · закрыта") || !strings.Contains(body, "Задача Т1") {
		t.Fatal("задача не появилась на доске")
	}
	post(400, link)
	post(400, url.Values{"action": {"issue-link"}, "issue": {"99"}})
	authors, err := e.app.Store.ListAuthors(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store.SetAuthorVerified(ctx, p.ID, authors[0].ID, true); err != nil {
		t.Fatal(err)
	}
	post(200, url.Values{"action": {"card-approve-plan"}, "card": {"4"}, "author": {fmt.Sprint(authors[0].ID)}, "points": {"5"}})
	post(200, url.Values{"action": {"card-close"}, "card": {"4"}, "author": {fmt.Sprint(authors[0].ID)}, "column": {"3"}, "title": {"Принято"}, "points": {"5"}, "confirmed": {"1"}, "evidence_kind": {"issue"}, "evidence_note": {"Подтверждена закрытая задача"}})
	post(200, url.Values{"action": {"card-delete"}, "card": {"4"}})
	post(400, link)
	post(200, url.Values{"action": {"card-add"}, "column": {"1"}, "title": {"Вручную"}, "points": {"25"}})
	post(200, url.Values{"action": {"issue-link"}, "issue": {"43"}, "card": {"5"}})
	board, err := e.app.Store.LoadBoard(ctx, p.ID)
	if err != nil || board.Columns[0].Cards[0].Points != 5 || board.Columns[0].Cards[0].IssueIID != 43 {
		t.Fatalf("связь существующей карточки: %+v %v", board, err)
	}
	d, err := e.app.Analyze(ctx, p.ID, app.DefaultPeriod(7, now), app.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Contribution.Total != 5 || len(d.Contribution.Events) != 1 || d.Snapshot.Delivery.AcceptedCount != 1 {
		t.Fatalf("двойной учёт: %+v, %+v", d.Contribution, d.Snapshot.Delivery)
	}
}

// Multiple reviewed PRs may prove one external issue, but neither may be
// re-used for a second award or disguised as a manually attested artifact.
func TestBoardExternalIssueClaimsLinkedPRs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "linked-pr-owner", "secure-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "linked-pr-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "linked evidence", RepoURL: e.repo, Provider: domain.ProviderT1Code, ProviderURL: "http://127.0.0.1:1", ProviderProjectID: "42"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	created, merged, reviewed := now.Add(-3*time.Hour), now.Add(-time.Hour), now.Add(-2*time.Hour)
	if err := e.app.Store.SaveIssues(ctx, p.ID, []domain.Issue{{IID: 77, Title: "Delivered issue", AssigneeLogin: "alice", AssigneeName: "Alice", State: "closed", CreatedAt: created, ClosedAt: &merged}}); err != nil {
		t.Fatal(err)
	}
	var mrs []domain.MergeRequest
	for _, iid := range []int{12, 13} {
		mrs = append(mrs, domain.MergeRequest{IID: iid, Title: fmt.Sprintf("PR %d", iid), AuthorLogin: "alice", AuthorName: "Alice", CreatedAt: created, MergedAt: &merged, State: "merged", HeadRevision: "head", ReviewsComplete: true, Reviews: []domain.Review{{AuthorLogin: "bob", AuthorName: "Bob", Kind: "approved", Revision: "head", EventKey: fmt.Sprintf("review:%d", iid), At: reviewed}}})
	}
	if err := e.app.Store.SaveMergeRequests(ctx, p.ID, mrs); err != nil {
		t.Fatal(err)
	}
	authors, err := e.app.Store.ListAuthors(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var aid int64
	for _, a := range authors {
		if a.Login == "alice" {
			aid = a.ID
		}
	}
	if aid == 0 {
		t.Fatal("missing author")
	}
	if err := e.app.Store.SetAuthorVerified(ctx, p.ID, aid, true); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/projects/%d/board", p.ID)
	load := func() domain.Board {
		b, err := e.app.Store.LoadBoard(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	post := func(want int, f url.Values) {
		t.Helper()
		f.Set("revision", fmt.Sprint(load().Revision))
		resp, body := owner.post(path, f)
		if resp.StatusCode != want {
			t.Fatalf("%s: status=%d want=%d [%s]", f.Get("action"), resp.StatusCode, want, body)
		}
	}
	issueCard := load().NextID
	post(200, url.Values{"action": {"issue-link"}, "issue": {"77"}})
	post(200, url.Values{"action": {"card-approve-plan"}, "card": {fmt.Sprint(issueCard)}, "points": {"7"}, "author": {fmt.Sprint(aid)}})
	post(200, url.Values{"action": {"card-close"}, "card": {fmt.Sprint(issueCard)}, "column": {"3"}, "title": {"Delivered issue"}, "confirmed": {"1"}, "evidence_kind": {"issue"}, "linked_prs": {"#13, #12,13"}, "evidence_note": {"Both changes approved and delivered"}})
	b := load()
	if b.Card(issueCard).Acceptance.PRRefs != "12,13" {
		t.Fatalf("PR claim normalization: %+v", b.Card(issueCard))
	}
	other := b.NextID
	post(200, url.Values{"action": {"card-add"}, "column": {"1"}, "title": {"Second result"}, "points": {"10"}, "author": {fmt.Sprint(aid)}})
	post(200, url.Values{"action": {"card-approve-plan"}, "card": {fmt.Sprint(other)}, "author": {fmt.Sprint(aid)}})
	close := url.Values{"action": {"card-close"}, "card": {fmt.Sprint(other)}, "column": {"3"}, "title": {"Second result"}, "confirmed": {"1"}, "evidence_kind": {"pr"}, "evidence_ref": {"12"}, "evidence_note": {"Attempted duplicate PR"}}
	post(409, close)
	close.Set("evidence_kind", "artifact")
	close.Set("evidence_ref", "https://github.com/team/repo/pull/13")
	post(400, close)
	d, err := e.app.Analyze(ctx, p.ID, app.DefaultPeriod(7, now), app.Scope{})
	if err != nil || d.Contribution.Total != 7 {
		t.Fatalf("duplicate award: %+v %v", d, err)
	}
	after := load()
	if after.Card(other).Closed {
		t.Fatal("rejected result was closed")
	}
}
