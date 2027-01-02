// Package report формирует отчёты о производительности в форматах HTML, Markdown, CSV и JSON.
package report

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	htmltpl "html/template"
	"io"
	"math"
	"strings"
	texttpl "text/template"
	"time"
	"unicode"

	"teampulse/internal/analysis"
	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/web/static/fonts"
	"teampulse/internal/zerocracy"
)

// Data — всё содержимое отчёта. Сохраняется в БД как JSON, поэтому
// старый отчёт можно перевыгрузить в любом формате без пересчёта.
type Data struct {
	// ScreenTheme is a display preference, not part of the archived report.
	ScreenTheme      string                    `json:"-"`
	PreviousQuality  *analysis.QualityScore    `json:"-"`
	Project          domain.Project            `json:"project"`
	Scope            string                    `json:"scope"` // «Весь проект», «Команда Backend», «Разработчик Иван»
	Period           domain.Period             `json:"period"`
	GeneratedAt      time.Time                 `json:"generated_at"`
	DeliveryRoster   []string                  `json:"delivery_roster,omitempty"`
	PreviousDelivery metrics.DeliveryCoverage  `json:"previous_delivery"`
	Agents           *analysis.AgentProfile    `json:"agents,omitempty"`
	QualityProfile   []analysis.QualitySignal  `json:"quality_profile,omitempty"`
	Quality          *analysis.QualityScore    `json:"quality,omitempty"`
	Snapshot         metrics.Snapshot          `json:"snapshot"`
	Trends           []analysis.Trend          `json:"trends"`
	Recommendations  []analysis.Recommendation `json:"recommendations"`
	Contribution     zerocracy.Contribution    `json:"contribution"`
	Suggestions      []zerocracy.Suggestion    `json:"suggestions"`
}

// Formats — поддерживаемые форматы и их MIME-типы.
var Formats = map[string]string{
	"html": "text/html; charset=utf-8",
	"md":   "text/markdown; charset=utf-8",
	"csv":  "text/csv; charset=utf-8",
	"json": "application/json",
}

//go:embed templates/*
var tplFS embed.FS

var funcs = map[string]any{
	"num":   Num,
	"hours": Hours,
	"pct":   Pct,
	"date":  func(t time.Time) string { return t.Format("02.01.2006") },
	"datetime": func(t time.Time) string {
		return t.Format("02.01.2006 15:04") + " UTC"
	},
	"lastDay":  func(t time.Time) string { return t.Add(-time.Second).Format("02.01.2006") },
	"verdict":  VerdictText,
	"severity": SeverityText,
	"kind":     func(k string) string { return zerocracy.KindTitles[k] },
	"signed":   func(v int) string { return fmt.Sprintf("%+d", v) },
	"delta":    Delta,
	"bars":     bars,

	"add": func(a, b int) int { return a + b },
	"deliveryMetric": func(key string) bool {
		d, ok := metrics.DefinitionByKey(key)
		return ok && d.Group == metrics.DeliveryGroup
	},
	"mdCell": strings.NewReplacer(
		"\r", " ", "\n", " ", "\t", " ",
		"&", "&amp;", "<", "&lt;", ">", "&gt;",
		"\\", "\\\\", "|", "\\|", "`", "\\`", "[", "\\[", "]", "\\]",
		"*", "\\*", "_", "\\_", "~", "\\~", "#", "\\#",
	).Replace,
}

var (
	htmlTpl = htmltpl.Must(htmltpl.New("report.html").Funcs(funcs).Funcs(htmltpl.FuncMap{
		"onestCyrillic": inlineFont(fonts.Cyrillic),
		"onestLatin":    inlineFont(fonts.Latin),
	}).ParseFS(tplFS, "templates/report.html"))
	mdTpl = texttpl.Must(texttpl.New("report.md").Funcs(funcs).ParseFS(tplFS, "templates/report.md"))
)

func inlineFont(data []byte) func() htmltpl.URL {
	encoded := htmltpl.URL("data:font/woff2;base64," + base64.StdEncoding.EncodeToString(data))
	return func() htmltpl.URL { return encoded }
}

// Render выводит отчёт в нужном формате.
func Render(w io.Writer, d *Data, format string) error {
	switch format {
	case "html":
		return htmlTpl.Execute(w, d)
	case "md":
		return mdTpl.Execute(w, d)
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(d)
	case "csv":
		return renderCSV(w, d)
	}
	return fmt.Errorf("%w: неизвестный формат %q", domain.ErrInvalid, format)
}

// Filename — имя файла для скачивания.
func Filename(d *Data, format string) string {
	name := strings.Map(func(r rune) rune {
		if r == ' ' || r == '/' || r == '\\' || r == '"' {
			return '_'
		}
		return r
	}, d.Project.Name)
	return fmt.Sprintf("teampulse_%s_%s_%s.%s", name, d.Period.From.Format("20060102"),
		d.Period.To.Add(-time.Second).Format("20060102"), format)
}

func renderCSV(w io.Writer, d *Data) error {
	_, _ = w.Write([]byte("\xef\xbb\xbf")) // BOM — Excel корректно покажет кириллицу
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	rows := [][]string{
		{"Отчёт TeamPulse", csvText(d.Project.Name), csvText(d.Scope), d.Period.From.Format("2006-01-02"), d.Period.To.Add(-time.Second).Format("2006-01-02")},
		{},
		{"Метрика", "Значение", "Ед.", "Прошлый период", "Изменение, %", "Оценка"},
	}
	if d.Project.SyncStatus == domain.SyncPartial {
		rows = append(rows, []string{"Синхронизация неполная. Часть истории или данных Т1 Код может отсутствовать."})
	}
	if a := d.Agents; a != nil {
		rows = append(rows, []string{"Разработка с ИИ", a.Git.String()}, []string{"Выпуски", "Размечено", itoa(a.Labeled), "Всего", itoa(a.Total), "Из Git", itoa(a.FromGit), "Конфликты", itoa(a.Conflicts)},
			[]string{"Режим и инструмент · риск · период", "Выпуски", "Ревью", "Тесты по журналу (+ / − / пропуск / неизвестно)", "Безопасность по журналу (+ / − / пропуск / неизвестно)", "Все отметки по журналу, не независимый CI", "Ревью мин, медиана (n)", "Правки мин, медиана (n)", "Сбои 14 дней", "95%", "Сбои в открытых окнах"})
		for _, g := range a.Groups {
			rows = append(rows, []string{g.Label(), itoa(g.Total), itoa(g.Reviewed), g.Tests.String(), g.Security.String(), itoa(g.Verified), g.ReviewMinutes.String(), g.FixMinutes.String(), g.Incidents.String(), g.Incidents.Interval(), g.Pending()})
		}
		for _, alert := range a.Alerts {
			rows = append(rows, []string{"Проверить", csvText(alert.Ref), alert.Reason})
		}
		rows = append(rows, []string{})
	}
	if x := d.Snapshot.Integrity; x.Version != 0 {
		ev := d.Snapshot.TestEvidence
		rows = append(rows, []string{}, []string{"Покрытие сведениями"},
			[]string{"Зрелые выпуски", itoa(d.Snapshot.Delivery.MatureChanges), "Влитые MR", itoa(d.Snapshot.Summary.MRMerged), "Подтверждённое формальное ревью", itoa(d.Snapshot.ReviewedMR), "Неполные данные ревью", itoa(d.Snapshot.ReviewUnknownMR)},
			[]string{"Коммиты с изменениями тестовых файлов", itoa(d.Snapshot.CommitsWithTests), "Из", itoa(d.Snapshot.EligibleCommits), "Не подтверждает прохождение тестов"},
			[]string{"Отметки тестов из журнала, не независимый CI", itoa(ev.Released), "Успешные", itoa(ev.Passed), "Неуспешные", itoa(ev.Failed), "Пропущены", itoa(ev.Skipped), "Неизвестно", itoa(ev.Unknown)},
			[]string{"Проверено коммитов", itoa(x.Commits), "От неподтверждённых идентичностей", itoa(x.UnverifiedCommits), "Идентичностей", itoa(x.UnverifiedAuthors)},
			[]string{"Сигнал", "Количество", "Единица", "Контекст (не доказательство нарушения и не штраф)"})
		for _, signal := range x.Signals {
			rows = append(rows, []string{signal.Name, itoa(signal.Count), signal.Unit, signal.Description})
		}
		if k := d.Snapshot.Knowledge; k.Version != 0 {
			rows = append(rows, []string{"Оценка знакомства с файлами (косвенная)", itoa(k.Tracked), "Выраженный основной кандидат", itoa(k.Clear), "Неопределённые", itoa(k.Uncertain), "Несколько кандидатов", itoa(k.Multiple)})
			for _, c := range k.Candidates {
				rows = append(rows, []string{"Возможный участник по истории", csvText(c.Name), itoa(c.Files), "Файлы могут пересекаться"})
			}
		}
	}
	if len(d.QualityProfile) > 0 {
		rows = append(rows, []string{"Качество разработки", "Сейчас", "Интервал Уилсона 95%", "Ранее", "Интервал Уилсона 95%", "Что проверить"})
		for _, s := range d.QualityProfile {
			rows = append(rows, []string{s.Title, s.Current.String(), s.Current.Interval(), s.Previous.String(), s.Previous.Interval(), csvText(s.Action)})
		}
	}
	if q := d.Quality; q != nil {
		title := "Наблюдаемые практики и выпуски"
		if d.Snapshot.Integrity.Version == 0 {
			title = "Архивный индекс качества"
		}
		rows = append(rows, []string{title, itoa(q.Points), "из " + itoa(q.Maximum)})
		for _, factor := range q.Factors {
			rows = append(rows, []string{factor.Title, Num(&factor.Value), "%", "вес " + itoa(factor.Weight)})
		}
	} else if d.Snapshot.Integrity.Version != 0 {
		rows = append(rows, []string{"Индекс недоступен", "Требуются не менее 10 зрелых выпусков и 10 MR, полные данные о формальном ревью и поставке"})
	}
	for _, t := range d.Trends {
		rows = append(rows, []string{csvText(t.Title), Num(t.Current), csvText(t.Unit), Num(t.Previous), Num(t.DeltaPct), VerdictText(t.Verdict)})
	}
	rows = append(rows, []string{}, []string{"Тип задачи", "Размер", "Принято", "Период"})
	for _, mix := range d.Snapshot.Delivery.TaskMix {
		rows = append(rows, []string{csvText(mix.Type), csvText(mix.Size), fmt.Sprint(mix.Count), "Текущий"})
	}
	for _, mix := range d.PreviousDelivery.TaskMix {
		rows = append(rows, []string{csvText(mix.Type), csvText(mix.Size), fmt.Sprint(mix.Count), "Предыдущий"})
	}
	rows = append(rows, []string{"Состав среза", csvText(strings.Join(d.DeliveryRoster, ", "))})
	rows = append(rows, []string{}, []string{"Разработчик", "Коммиты", "Активные дни", "Строк +", "Строк -",
		"Медиана коммита", "Коммиты с изменениями тестов, %", "Качество сообщений, %", "MR влито", "Lead time MR, ч",
		"Ревью", "Задачи закрыты", "Файлов во владении", "Баллы Zerocracy"})
	points := map[int64]int{}
	for _, s := range d.Contribution.Scores {
		if d.Contribution.Mode != "" {
			points[s.AuthorID] = s.AcceptedPoints
		} else {
			points[s.AuthorID] = s.Points
		}
	}
	for _, a := range d.Snapshot.Authors {
		rows = append(rows, []string{csvText(a.Name), itoa(a.Commits), itoa(a.ActiveDays), itoa(a.Additions), itoa(a.Deletions),
			Num(a.MedianCommitSize), Num(a.TestRatio), Num(a.MessageQuality), itoa(a.MRMerged), Num(a.MRLeadTimeMedianH),
			itoa(a.ReviewsGiven), itoa(a.IssuesClosed), itoa(a.FilesOwned), itoa(points[a.AuthorID])})
	}
	if d.Contribution.Mode != "" {
		rows = append(rows, []string{}, []string{"Принятые баллы", itoa(d.Contribution.AcceptedTotal), "Исторические (не проверены новой методикой)", itoa(d.Contribution.LegacyTotal)}, []string{"Неподтверждённые результаты", itoa(len(d.Contribution.Provisional)), "Просрочка без баллов", itoa(len(d.Contribution.Overdue))})
		rows = append(rows, []string{"Участник", "Принятые баллы", "Исторические баллы", "Доля принятых, %"})
		for _, s := range d.Contribution.Scores {
			rows = append(rows, []string{csvText(s.Name), itoa(s.AcceptedPoints), itoa(s.LegacyPoints), fmt.Sprint(s.Share)})
		}
		rows = append(rows, []string{}, []string{"Дата", "Участник", "Роль", "Канонический результат", "Основание", "Версия правил", "Историческое", "Поправка к", "Баллы"})
		for _, e := range d.Contribution.Events {
			rows = append(rows, []string{e.At.Format(time.RFC3339), csvText(e.AuthorName), csvText(e.Role), csvText(e.ResultKey), csvText(e.Evidence), fmt.Sprint(e.PolicyVersion), fmt.Sprint(e.Legacy), csvText(e.CorrectionOf), itoa(e.Points)})
		}
	}
	rows = append(rows, []string{}, []string{"Неделя", "Коммиты", "Активные авторы", "MR влито", "Задачи закрыты", "Принятые задачи"})
	for _, wp := range d.Snapshot.Weekly {
		rows = append(rows, []string{wp.WeekStart.Format("2006-01-02"), itoa(wp.Commits), itoa(wp.ActiveAuthors), itoa(wp.MRMerged), itoa(wp.IssuesClosed), Num(wp.AcceptedTasks)})
	}
	rows = append(rows, []string{}, []string{"Важность", "Вывод", "Рекомендация"})
	for _, r := range d.Recommendations {
		rows = append(rows, []string{SeverityText(r.Severity), csvText(r.Title), csvText(r.Advice)})
	}
	if err := cw.WriteAll(rows); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func csvText(value string) string {
	switch trimmed := strings.TrimLeftFunc(value, unicode.IsSpace); {
	case strings.HasPrefix(trimmed, "="), strings.HasPrefix(trimmed, "+"),
		strings.HasPrefix(trimmed, "-"), strings.HasPrefix(trimmed, "@"),
		strings.HasPrefix(trimmed, "＝"), strings.HasPrefix(trimmed, "＋"),
		strings.HasPrefix(trimmed, "－"), strings.HasPrefix(trimmed, "＠"),
		strings.HasPrefix(value, "\t"), strings.HasPrefix(value, "\r"), strings.HasPrefix(value, "\n"):
		return "'" + value
	default:
		return value
	}
}

// Num форматирует необязательное число: «—» при отсутствии данных.
func Num(v *float64) string {
	if v == nil {
		return "—"
	}
	if *v == math.Trunc(*v) && math.Abs(*v) < 1e12 {
		return fmt.Sprintf("%.0f", *v)
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", *v), "0"), ".")
}

// Hours выводит длительность в часах человекочитаемо: «5 ч», «2,5 дн».
func Hours(v *float64) string {
	if v == nil {
		return "—"
	}
	if *v >= 48 {
		d := *v / 24
		return strings.Replace(fmt.Sprintf("%.1f дн", d), ".0 ", " ", 1)
	}
	return fmt.Sprintf("%.1f ч", *v)
}

// Pct выводит процент.
func Pct(v *float64) string {
	if v == nil {
		return "—"
	}
	return Num(v) + "%"
}

// Delta выводит изменение со знаком.
func Delta(v *float64) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%+.0f%%", *v)
}

// VerdictText — подпись оценки тренда.
func VerdictText(v analysis.Verdict) string {
	switch v {
	case analysis.Improved:
		return "улучшение"
	case analysis.Worsened:
		return "ухудшение"
	case analysis.Stable:
		return "стабильно"
	case analysis.Changed:
		return "изменилось"
	}
	return "нет данных"
}

// SeverityText — подпись важности рекомендации.
func SeverityText(s analysis.Severity) string {
	switch s {
	case analysis.Critical:
		return "Критично"
	case analysis.Warning:
		return "Внимание"
	case analysis.Good:
		return "Хорошо"
	}
	return "Инфо"
}

type bar struct {
	X, Y, W, H float64
	Center     float64
	Label      string
	Value      int
	ShowDate   bool
}

type weeklyChart struct {
	Peak       int
	ShowValues bool
	Bars       []bar
}

// bars строит геометрию SVG-гистограммы коммитов по неделям для печатного отчёта.
func bars(weeks []metrics.WeekPoint) *weeklyChart {
	peak := 0
	for _, w := range weeks {
		peak = max(peak, w.Commits)
	}
	if peak == 0 {
		return nil
	}
	const left, width, height, baseline = 42.0, 358.0, 112.0, 136.0
	step := width / float64(len(weeks))
	barWidth := min(36, step*0.7)
	labelStep := max(1, (len(weeks)+5)/6)
	chart := &weeklyChart{Peak: peak, ShowValues: len(weeks) <= 8, Bars: make([]bar, 0, len(weeks))}
	for i, w := range weeks {
		h := float64(w.Commits) / float64(peak) * height
		center := left + (float64(i)+0.5)*step
		chart.Bars = append(chart.Bars, bar{X: center - barWidth/2, Y: baseline - h, W: barWidth, H: h, Center: center,
			Label: w.WeekStart.Format("02.01"), Value: w.Commits, ShowDate: i%labelStep == 0})
	}
	return chart
}

func itoa(v int) string { return fmt.Sprint(v) }

// Bytes — удобная обёртка для сохранения отчёта в память.
func Bytes(d *Data, format string) ([]byte, error) {
	var buf bytes.Buffer
	err := Render(&buf, d, format)
	return buf.Bytes(), err
}
