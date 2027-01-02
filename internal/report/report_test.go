package report

import (
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"teampulse/internal/analysis"
	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/zerocracy"
)

func sample() *Data {
	t0 := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	merged := t0.Add(30 * time.Hour)
	ds := &domain.Dataset{
		Authors: map[int64]domain.Author{1: {ID: 1, Name: "Иван <script>"}},
		Commits: []domain.Commit{{SHA: "abcdef123", AuthorID: 1, AuthoredAt: t0.Add(10 * time.Hour), Message: "feat: x #1",
			Additions: 5, Files: []domain.FileChange{{Path: "a.go", Additions: 5}}}},
		MergeRequests: []domain.MergeRequest{{IID: 1, AuthorID: 1, CreatedAt: t0, MergedAt: &merged, Additions: 5}},
	}
	p := domain.Period{From: t0, To: t0.AddDate(0, 0, 14)}
	snap := metrics.Compute(ds, p, nil, metrics.DefaultOptions())
	prev := metrics.Compute(ds, p.Previous(), nil, metrics.DefaultOptions())
	tr := analysis.Trends(snap.Summary, prev.Summary)
	return &Data{
		Project: domain.Project{Name: "demo"}, Scope: "Весь проект", Period: p, GeneratedAt: t0,
		Snapshot: snap, Trends: tr, Recommendations: analysis.Recommend(snap, tr),
		Contribution: zerocracy.Evaluate(ds, p, nil, zerocracy.DefaultPolicy()),
	}
}

func TestRenderAllFormats(t *testing.T) {
	d := sample()
	for format := range Formats {
		b, err := Bytes(d, format)
		if err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		s := string(b)
		if !strings.Contains(s, "demo") {
			t.Errorf("%s: нет имени проекта", format)
		}
		if format != "json" && !strings.Contains(s, "Коммиты") {
			t.Errorf("%s: нет таблицы метрик", format)
		}
	}
	html, _ := Bytes(d, "html")
	if strings.Contains(string(html), "<script>") {
		t.Error("HTML-отчёт должен экранировать пользовательские данные")
	}
	if strings.Count(string(html), "data:font/woff2;base64,d09GMg") != 2 {
		t.Error("HTML-отчёт должен содержать оба поднабора Onest")
	}
	var back Data
	js, _ := Bytes(d, "json")
	if err := json.Unmarshal(js, &back); err != nil || back.Snapshot.Summary.Commits != 1 {
		t.Fatalf("JSON должен читаться обратно: %v", err)
	}
	csv, _ := Bytes(d, "csv")
	if !strings.HasPrefix(string(csv), "\xef\xbb\xbf") {
		t.Error("CSV должен начинаться с BOM для Excel")
	}
	if _, err := Bytes(d, "pdf"); err == nil {
		t.Error("неизвестный формат должен давать ошибку")
	}
	if got := Filename(d, "md"); got != "teampulse_demo_20260302_20260315.md" {
		t.Errorf("имя файла: %s", got)
	}
}

func TestFormatting(t *testing.T) {
	v := func(f float64) *float64 { return &f }
	if Num(nil) != "—" || Num(v(3)) != "3" || Num(v(2.25)) != "2.2" && Num(v(2.25)) != "2.3" {
		t.Errorf("Num: %q %q", Num(v(3)), Num(v(2.25)))
	}
	if Hours(v(5)) != "5.0 ч" || Hours(v(72)) != "3 дн" {
		t.Errorf("Hours: %q %q", Hours(v(5)), Hours(v(72)))
	}
}

func TestHTMLWeeklyActivity(t *testing.T) {
	d := sample()
	active, err := Bytes(d, "html")
	if err != nil || !strings.Contains(string(active), `<svg viewBox="0 0 420 164"`) {
		t.Fatalf("график за период с коммитами: %v", err)
	}
	d.Snapshot.Summary = metrics.Summary{}
	for i := range d.Snapshot.Weekly {
		d.Snapshot.Weekly[i].Commits = 0
	}
	empty, err := Bytes(d, "html")
	if err != nil || !strings.Contains(string(empty), "За период нет коммитов") || strings.Contains(string(empty), "<svg") {
		t.Fatalf("нулевой период должен показывать сообщение вместо графика: %v", err)
	}
}

func TestCSVUserTextIsLiteral(t *testing.T) {
	d := sample()
	d.Project.Name = "=1+1"
	d.Snapshot.Authors[0].Name = "  +1"
	var out strings.Builder
	if err := Render(&out, d, "csv"); err != nil {
		t.Fatal(err)
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(out.String(), "\ufeff")))
	r.Comma, r.FieldsPerRecord = ';', -1
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if rows[0][1] != "'=1+1" {
		t.Fatalf("project cell: %q", rows[0][1])
	}
	for _, row := range rows {
		if row[0] == "'  +1" {
			return
		}
	}
	t.Fatal("escaped author name not found")
}

func TestQualitySnapshot(t *testing.T) {
	d := sample()
	d.QualityProfile = analysis.QualityProfile(d.Snapshot, metrics.Snapshot{})
	d.Quality = analysis.AssessQuality(d.Snapshot.Summary)
	d.Project.SyncStatus = domain.SyncPartial
	d.Snapshot.Summary = metrics.Summary{}
	for _, format := range []string{"html", "csv", "md", "json"} {
		data, err := Bytes(d, format)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "MR с формальным независимым ревью") || strings.Contains(string(data), "%!") {
			t.Errorf("%s: профиль качества", format)
		}
		if !strings.Contains(string(data), "Коммиты до 500 строк") {
			t.Errorf("%s: потеряна методика индекса", format)
		}
		if format != "json" && !strings.Contains(string(data), "Синхронизация неполная") {
			t.Errorf("%s: нет предупреждения", format)
		}
	}
}

func TestAgentsArchive(t *testing.T) {
	d := sample()
	d.Agents = &analysis.AgentProfile{Total: 1, Labeled: 1, Groups: []analysis.AgentGroup{{Mode: "agent", Total: 1, Risk: "high", Period: "current"}}, Alerts: []analysis.ReleaseAlert{{Ref: "!73", Reason: "проверить ревью"}}}
	js, err := Bytes(d, "json")
	var saved Data
	if err != nil || json.Unmarshal(js, &saved) != nil || saved.Agents == nil {
		t.Fatal("archive", err)
	}
	for _, format := range []string{"csv", "html", "md"} {
		b, err := Bytes(&saved, format)
		if err != nil || !strings.Contains(string(b), "Агент · высокий") || !strings.Contains(string(b), "!73") || strings.Contains(string(b), "%!") {
			t.Errorf("%s: %v", format, err)
		}
	}
}

func TestMarkdownUserTextIsLiteral(t *testing.T) {
	d := sample()
	d.Project.Name = "A & B\n# Заголовок"
	d.Scope = "![logo](image.png)"
	d.Snapshot.Hotspots = []metrics.Hotspot{{Path: "src/a`|<img>\rmain.go"}}
	d.Suggestions = []zerocracy.Suggestion{{
		Title: "[task](link)", Candidates: []zerocracy.Candidate{{Name: "**author**"}},
	}}
	b, err := Bytes(d, "md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`A &amp; B \# Заголовок`, `!\[logo\](image.png)`, "Иван &lt;script&gt;",
		"src/a\\`\\|&lt;img&gt; main.go", `\[task\](link)`, `\*\*author\*\*`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("нет экранированного значения %q", want)
		}
	}
}

func TestHTMLScreenThemeDoesNotChangeArchiveOrPrint(t *testing.T) {
	d := sample()
	for _, preference := range []string{"", "dark", "light", "unexpected"} {
		d.ScreenTheme = preference
		b, err := Bytes(d, "html")
		if err != nil {
			t.Fatal(err)
		}
		page := string(b)
		if strings.Contains(page, "color-scheme: dark;") != (preference == "dark") ||
			strings.Contains(page, "(prefers-color-scheme: dark)") ||
			!strings.Contains(page, "@media print") {
			t.Fatalf("неверная экранная палитра (%q)", preference)
		}
	}
	archive, err := Bytes(d, "json")
	if err != nil || strings.Contains(string(archive), "ScreenTheme") || strings.Contains(string(archive), "unexpected") {
		t.Fatal("настройка экрана попала в данные отчёта")
	}
}

func TestIntegrityEvidenceReportParity(t *testing.T) {
	d := sample()
	d.Snapshot.Ownership = nil
	d.Snapshot.Knowledge = metrics.KnowledgeCoverage{Version: 1, Tracked: 2, Uncertain: 2, Multiple: 2, Candidates: []metrics.KnowledgeCandidate{{Name: "Candidate-only", Files: 2}}}
	d.Snapshot.Summary.BusFactor = 0
	d.Snapshot.ReviewUnknownMR = 1
	d.Snapshot.TestEvidence = metrics.TestEvidenceCoverage{Released: 2, Passed: 1, Unknown: 1}
	d.Snapshot.Integrity.Signals = []metrics.ActivitySignal{{Name: "Повторные ссылки", Count: 5, Unit: "коммитов", Description: "Требуется проверка"}}
	d.Quality = analysis.AssessSnapshotQuality(d.Snapshot)
	if d.Quality != nil || d.Contribution.AcceptedTotal != 0 {
		t.Fatalf("unexpected inferred award: %+v", d)
	}
	for _, format := range []string{"html", "md", "csv"} {
		b, err := Bytes(d, format)
		if err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		out := string(b)
		for _, v := range []string{"Candidate-only", "Повторные ссылки", "CI", "Покрытие сведениями"} {
			if !strings.Contains(out, v) {
				t.Errorf("%s: evidence missing %s", format, v)
			}
		}
		if strings.Contains(out, "из 100") {
			t.Errorf("%s: unknown quality shown as rating", format)
		}
	}
}
