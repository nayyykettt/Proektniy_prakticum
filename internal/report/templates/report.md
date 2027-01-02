# Отчёт о производительности: {{mdCell .Project.Name}}

{{mdCell .Scope}} · период {{date .Period.From}} — {{lastDay .Period.To}} · сформирован {{datetime .GeneratedAt}}

{{if eq .Project.SyncStatus "partial"}}Синхронизация неполная. Часть истории или данных Т1 Код может отсутствовать.
{{end}}
{{with .QualityProfile}}
## Качество разработки

| Показатель | Сейчас | Прошлый период | Что проверить |
|---|---|---|---|
{{range .}}| {{mdCell .Title}} | {{.Current}} ({{.Current.Interval}}) | {{.Previous}} ({{.Previous.Interval}}) | {{mdCell .Action}} |
{{end}}
В скобках указан 95%-й интервал Уилсона. Он не учитывает пропуски в журнале и зависимость между событиями.
{{end}}
{{with .Quality}}**{{if $.Snapshot.Integrity.Version}}Наблюдаемые практики и выпуски{{else}}Архивный индекс качества{{end}}** ({{len .Factors}} факторов) — {{.Points}} из {{.Maximum}}. Сравнивайте только одинаковые наборы показателей.
{{range .Factors}}
- {{mdCell .Title}} — {{.Value}}% (вес {{.Weight}}){{end}}
{{end}}
{{with .Agents}}
## Разработка с ИИ

{{.Git}}

  {{if .Groups}}
Размечено {{.Labeled}} из {{.Total}} изменений за период, из них по Git — {{.FromGit}}. Конфликтов — {{.Conflicts}}. Сравнивайте изменения одинакового риска. Разница между группами сама по себе не доказывает влияние ИИ.

| Режим и инструмент · риск · период | Выпуски | Ревью | Тесты | Безопасность | Все отметки | Ревью, мин | Правки, мин | Сбои за 14 дней (95%) | Сбои в открытых окнах |
|---|---|---|---|---|---|---|---|---|---|
{{range .Groups}}| {{.Label}} | {{.Total}} | {{.Reviewed}} | {{.Tests}} | {{.Security}} | {{.Verified}} | {{.ReviewMinutes}} | {{.FixMinutes}} | {{.Incidents}} ({{.Incidents.Interval}}) | {{.Pending}} |
{{end}}
В столбцах тестов и безопасности указано число успешных, неуспешных, пропущенных и неизвестных проверок в этом порядке. Все отметки означают наличие записи об ответе другого человека до выпуска и успешных результатов тестов и проверки безопасности в журнале. Это не независимая проверка CI. Время указано в человеко-минутах до выпуска, медиана и число наблюдений.
{{else}}Нет записей о выпусках за оба периода. Для сравнения укажите режим разработки и результаты проверок в журнале поставки.{{end}}
{{range .Alerts}}
- Проверить {{mdCell .Ref}} — {{mdCell .Reason}}{{end}}
{{end}}

## Ключевые метрики

| Метрика | Значение | Прошлый период | Изменение | Оценка |
|---|---:|---:|---:|---|
{{range .Trends}}{{if or .Current (deliveryMetric .Key)}}| {{mdCell .Title}} | {{num .Current}} {{.Unit}} | {{num .Previous}} | {{delta .DeltaPct}} | {{verdict .Verdict}} |
{{end}}{{end}}
{{if or .Snapshot.Delivery.TaskMix .PreviousDelivery.TaskMix}}
## Принятые задачи
{{with $.DeliveryRoster}}
Текущий состав среза для обоих периодов — {{range $i, $name := .}}{{if $i}}, {{end}}{{mdCell $name}}{{end}}.
{{end}}
| Неделя с понедельника (UTC) | Принято |
|---|---:|
{{range $.Snapshot.Weekly}}| {{date .WeekStart}} | {{num .AcceptedTasks}} |
{{end}}
| Тип | Размер | Принято | Период |
|---|---|---:|---|
{{range $.Snapshot.Delivery.TaskMix}}| {{mdCell (or .Type "—")}} | {{mdCell (or .Size "—")}} | {{.Count}} | Текущий |
{{end}}{{range $.PreviousDelivery.TaskMix}}| {{mdCell (or .Type "—")}} | {{mdCell (or .Size "—")}} | {{.Count}} | Предыдущий |
{{end}}{{end}}{{with .Recommendations}}
## Выводы и рекомендации
{{range .}}
- **{{severity .Severity}}: {{mdCell .Title}}.** {{mdCell .Advice}}{{end}}
{{end}}
{{if .Snapshot.Integrity.Version}}
## Покрытие сведениями

Зрелых выпусков — {{.Snapshot.Delivery.MatureChanges}}, влитых MR — {{.Snapshot.Summary.MRMerged}}. Для индекса требуется минимум по 10 и полная история формальных ревью; индекс не доказывает качество кода. {{if not .Quality}}Индекс недоступен.{{end}} Формальное ревью подтверждено у {{.Snapshot.ReviewedMR}} из {{.Snapshot.Summary.MRMerged}} MR, неполные сведения у {{.Snapshot.ReviewUnknownMR}}. Тестовые файлы затронуты в {{.Snapshot.CommitsWithTests}} из {{.Snapshot.EligibleCommits}} учитываемых коммитов.

{{with .Snapshot.TestEvidence}}Журнал поставки: {{.Released}} выпусков; успешные тесты отмечены у {{.Passed}}, неуспешные у {{.Failed}}, пропущены у {{.Skipped}}, неизвестны у {{.Unknown}}. Независимых результатов CI нет.{{end}}

{{with .Snapshot.Integrity}}Проверено {{.Commits}} коммитов; {{.UnverifiedCommits}} от {{.UnverifiedAuthors}} неподтверждённых идентичностей.

{{range .Signals}}- {{mdCell .Name}}: {{.Count}} {{.Unit}}. {{.Description}}
{{else}}Нет проверяемых признаков.{{end}}
{{end}}
Сигналы не доказывают нарушение и не меняют баллы автоматически.
{{end}}

## Активность разработчиков (не оценка принятых результатов)

| Разработчик | Коммиты | Акт. дни | Медиана коммита | Затронуты тесты | MR | Lead time | Ревью | Задачи |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
{{range .Snapshot.Authors}}| {{mdCell .Name}} | {{.Commits}} | {{.ActiveDays}} | {{num .MedianCommitSize}} | {{pct .TestRatio}} | {{.MRMerged}} | {{hours .MRLeadTimeMedianH}} | {{.ReviewsGiven}} | {{.IssuesClosed}} |
{{end}}
{{if .Contribution.Mode}}
**Принятые баллы:** {{.Contribution.AcceptedTotal}}. **Исторические начисления:** {{.Contribution.LegacyTotal}} (отдельно; не подтверждены новой методикой). Неподтверждённые результаты: {{len .Contribution.Provisional}}; просрочка на конец периода: {{len .Contribution.Overdue}} (без баллов).
{{else}}
_Архивная оценка по прежней методике — не сравнивать с баллами за принятые результаты._
{{end}}
{{with .Contribution.Scores}}
## Баллы Zerocracy

| Разработчик | Баллы | Доля |
|---|---:|---:|
{{range .}}| {{mdCell .Name}} | {{if $.Contribution.Mode}}{{.AcceptedPoints}} (истор.: {{.LegacyPoints}}){{else}}{{.Points}}{{end}} | {{.Share}}% |
{{end}}{{end}}
{{if .Contribution.Mode}}{{with .Contribution.Events}}
### Журнал принятых результатов и поправок
| Дата | Автор | Результат / подтверждение | Правила и происхождение | Баллы |
|---|---|---|---|---:|
{{range .}}| {{datetime .At}} | {{mdCell .AuthorName}} {{mdCell .Role}} | {{mdCell .Reason}} / {{mdCell .Evidence}} | {{mdCell .Ref}} · {{kind .Kind}}{{if .Legacy}} · историческое{{end}}{{with .PolicyVersion}} · №{{.}}{{end}}{{with .CorrectionOf}} · поправка к {{mdCell .}}{{end}} | {{signed .Points}} |
{{end}}{{end}}{{end}}
{{with .Snapshot.Hotspots}}
## Горячие точки кода

| Файл | Изменений | Строк | Авторов |
|---|---:|---:|---:|
{{range .}}| {{mdCell .Path}} | {{.Changes}} | {{.Churn}} | {{.Authors}} |
{{end}}{{end}}
**Оценка концентрации знаний:** {{if .Snapshot.Summary.BusFactor}}{{.Snapshot.Summary.BusFactor}}{{else}}недостаточно данных{{end}} (активных файлов: {{.Snapshot.Summary.FilesTracked}}). {{if .Snapshot.Knowledge.Version}}Однозначный основной кандидат — {{.Snapshot.Knowledge.Clear}}, несколько кандидатов — {{.Snapshot.Knowledge.Multiple}}, неопределённость — {{.Snapshot.Knowledge.Uncertain}}. Это косвенная оценка.{{else}}Архивная методика.{{end}}
{{with .Snapshot.Knowledge.Candidates}}
Возможные участники по истории (файлы могут пересекаться):
{{range .}}- {{mdCell .Name}}: {{.Files}} файлов
{{end}}{{end}}
{{with .Suggestions}}
## Распределение открытых задач
{{range .}}{{$c := index .Candidates 0}}
- #{{.IssueIID}} {{mdCell .Title}} → **{{mdCell $c.Name}}** ({{mdCell $c.Reason}}){{end}}
{{end}}
---
_Методика: merge-коммиты и vendor/lock/сгенерированные файлы исключены, для длительностей — медианы, строки кода — только контекст. Формулы — docs/metrics.md._
