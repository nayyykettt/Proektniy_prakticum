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
{{with .Quality}}**Индекс качества** ({{len .Factors}} из 5 факторов) — {{.Points}} из {{.Maximum}}. Сравнивайте только одинаковые наборы показателей.
{{range .Factors}}
- {{mdCell .Title}} — {{.Value}}% (вес {{.Weight}}){{end}}
{{end}}
{{with .Agents}}
## Разработка с ИИ

{{.Git}}

  {{if .Groups}}
Размечено {{.Labeled}} из {{.Total}} изменений за период, из них по Git — {{.FromGit}}. Конфликтов — {{.Conflicts}}. Сравнивайте изменения одинакового риска. Разница между группами сама по себе не доказывает влияние ИИ.

| Режим и инструмент · риск · период | Выпуски | Ревью | Тесты | Безопасность | Все проверки | Ревью, мин | Правки, мин | Сбои за 14 дней (95%) | Сбои в открытых окнах |
|---|---|---|---|---|---|---|---|---|---|
{{range .Groups}}| {{.Label}} | {{.Total}} | {{.Reviewed}} | {{.Tests}} | {{.Security}} | {{.Verified}} | {{.ReviewMinutes}} | {{.FixMinutes}} | {{.Incidents}} ({{.Incidents.Interval}}) | {{.Pending}} |
{{end}}
В столбцах тестов и безопасности указано число успешных, неуспешных, пропущенных и неизвестных проверок в этом порядке. Все проверки включают ответ другого человека до выпуска, успешные тесты и проверку безопасности. Время указано в человеко-минутах до выпуска, медиана и число наблюдений.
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
## Вклад разработчиков

| Разработчик | Коммиты | Акт. дни | Медиана коммита | С тестами | MR | Lead time | Ревью | Задачи |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
{{range .Snapshot.Authors}}| {{mdCell .Name}} | {{.Commits}} | {{.ActiveDays}} | {{num .MedianCommitSize}} | {{pct .TestRatio}} | {{.MRMerged}} | {{hours .MRLeadTimeMedianH}} | {{.ReviewsGiven}} | {{.IssuesClosed}} |
{{end}}
{{with .Contribution.Scores}}
## Баллы Zerocracy

| Разработчик | Баллы | Доля |
|---|---:|---:|
{{range .}}| {{mdCell .Name}} | {{.Points}} | {{.Share}}% |
{{end}}{{end}}
{{with .Snapshot.Hotspots}}
## Горячие точки кода

| Файл | Изменений | Строк | Авторов |
|---|---:|---:|---:|
{{range .}}| {{mdCell .Path}} | {{.Changes}} | {{.Churn}} | {{.Authors}} |
{{end}}{{end}}
**Bus factor:** {{.Snapshot.Summary.BusFactor}} (активных файлов: {{.Snapshot.Summary.FilesTracked}})
{{with .Suggestions}}
## Распределение открытых задач
{{range .}}{{$c := index .Candidates 0}}
- #{{.IssueIID}} {{mdCell .Title}} → **{{mdCell $c.Name}}** ({{mdCell $c.Reason}}){{end}}
{{end}}
---
_Методика: merge-коммиты и vendor/lock/сгенерированные файлы исключены, для длительностей — медианы, строки кода — только контекст. Формулы — docs/metrics.md._
