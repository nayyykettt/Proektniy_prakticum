//go:build integration

// Интеграционный сценарий с реальным публичным репозиторием (требование ТЗ, спринт 3).
// Запуск: go test -tags integration ./internal/app/ (нужен доступ в интернет).
package app

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/provider"
	"teampulse/internal/report"
	"teampulse/internal/secure"
)

func TestRealRepository(t *testing.T) {
	repoURL := os.Getenv("TP_IT_REPO")
	if repoURL == "" {
		repoURL = "https://github.com/go-git/go-billy"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	a := newApp(t, false) // как в продакшене: только https, защита от SSRF
	a.Cfg.MaxCommits = 20000
	a.Cfg.CloneTimeout = 2 * time.Minute

	p, err := a.CreateProject(ctx, 0, ProjectInput{Name: "real", RepoURL: repoURL})
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.Sync(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Git history and the anonymous GitHub REST quota are independent.
	if res.Status == domain.SyncPartial {
		meta, e := a.Store.PullMeta(ctx, p.ID)
		if e != nil || len(res.Warnings) != 1 {
			t.Fatalf("неожиданный частичный результат: %+v %v", res, e)
		}
		switch {
		case meta.RetryAt.After(time.Now()) && strings.Contains(res.Warnings[0], "лимит"):
			t.Logf("GitHub REST ограничен до %s, проверяем Git и сохранённую историю", meta.RetryAt)
		case res.Warnings[0] == provider.ErrPartialPulls.Error() && meta.Warning == res.Warnings[0]:
			t.Log("Детали PR будут догружены следующим проходом; проверяем Git и сохранённую историю")
		default:
			t.Fatalf("неожиданный частичный результат: %+v", res)
		}
	} else if res.Status != domain.SyncOK {
		t.Fatal(res.Status)
	}
	if res.NewCommits < 50 || res.Truncated || res.Skipped != 0 {
		t.Fatalf("ожидалась полная загрузка истории: %+v", res)
	}
	t.Logf("загружено коммитов: %d за %s", res.NewCommits, res.Duration)

	// Повторная синхронизация идёт через fetch и ничего не дублирует.
	res, err = a.Sync(ctx, p.ID)
	if err != nil || res.NewCommits != 0 {
		t.Fatalf("инкрементальная синхронизация: %+v %v", res, err)
	}

	period := domain.Period{From: time.Now().AddDate(-5, 0, 0), To: time.Now()}
	graph, err := a.Graph(ctx, p.ID, period, GraphFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	count := len(graph.Files)
	for _, author := range graph.Authors {
		if author.Visible {
			count++
		}
	}
	if len(graph.Files) == 0 || count > 100 {
		t.Fatalf("граф: файлов %d, узлов %d", len(graph.Files), count)
	}
	for _, file := range graph.Files {
		seen := map[int64]bool{}
		total := 0
		for _, edge := range file.Edges {
			if seen[edge.Author] || edge.Commits <= 0 {
				t.Fatalf("некорректная связь %s: %+v", file.Path, edge)
			}
			seen[edge.Author] = true
			total += edge.Commits
		}
		if !seen[graph.Focus] || total != file.Commits {
			t.Fatalf("несогласованные связи файла %s", file.Path)
		}
	}
	t.Logf("граф: %d узлов, %d файлов из %d, общих за период %d", count, len(graph.Files), graph.Matches, graph.Shared)
	d, err := a.Analyze(ctx, p.ID, period, Scope{})
	if err != nil {
		t.Fatal(err)
	}
	s := d.Snapshot.Summary
	if s.Commits == 0 || s.ActiveAuthors == 0 || s.MedianCommitSize == nil || s.FilesTracked == 0 || len(d.Snapshot.Hotspots) == 0 {
		t.Fatalf("метрики не рассчитаны: %+v", s)
	}
	t.Logf("за 5 лет: %d коммитов, %d авторов, %d файлов, медиана %v строк", s.Commits, s.ActiveAuthors, s.FilesTracked, *s.MedianCommitSize)
	for _, au := range d.Snapshot.Authors {
		if strings.Contains(au.Name, "[bot]") {
			t.Errorf("боты должны исключаться из метрик: %s", au.Name)
		}
	}

	rep, err := a.GenerateReport(ctx, p.ID, period, 0, "manual")
	if err != nil {
		t.Fatal(err)
	}
	loaded, _, err := a.LoadReport(ctx, rep.ID)
	if err != nil {
		t.Fatal(err)
	}
	for format := range report.Formats {
		if _, err := report.Bytes(loaded, format); err != nil {
			t.Errorf("отчёт %s: %v", format, err)
		}
	}
}

// TestRealT1Code только читает данные настроенного стенда. Ничего не назначает.
func TestRealT1Code(t *testing.T) {
	base, project, token := os.Getenv("TP_IT_T1_URL"), os.Getenv("TP_IT_T1_PROJECT"), os.Getenv("TP_IT_T1_TOKEN")
	if base == "" || project == "" || token == "" {
		t.Skip("нет конфигурации для реального Т1 Код")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	a := newApp(t, false)
	if _, err := secure.ValidateRemoteURL(ctx, base, false); err != nil {
		t.Fatal(err)
	}
	p := domain.Project{Name: "T1", RepoURL: "fixture", Provider: domain.ProviderT1Code, ProviderURL: base, ProviderProjectID: project}
	if err := a.Store.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	var err error
	if p.TokenEnc, err = a.Box.Encrypt(token); err != nil {
		t.Fatal(err)
	}
	var result SyncResult
	if err := a.syncProvider(ctx, p, &result); err != nil {
		t.Fatal(err)
	}
	if result.MergeRequests == 0 || result.Issues == 0 {
		t.Fatal("для проверки нужен проект с MR и задачами")
	}
	if _, err := a.GenerateReport(ctx, p.ID, DefaultPeriod(90, time.Now().UTC()), 0, "manual"); err != nil {
		t.Fatal(err)
	}
	t.Logf("получено MR %d, задач %d", result.MergeRequests, result.Issues)
}
