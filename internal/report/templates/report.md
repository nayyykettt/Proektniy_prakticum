# Отчёт о производительности: {{.Project.Name}}

{{.Scope}} · период {{date .Period.From}} — {{lastDay .Period.To}} · сформирован {{datetime .GeneratedAt}}

{{if eq .Project.SyncStatus "partial"}}Синхронизация неполная. Часть истории или данных Т1 Код может отсутствовать.
{{end}}
{{with .Quality}}**Индекс качества** — {{.Points}} из {{.Maximum}}. Сравнивайте только одинаковые наборы показателей.
{{range .Factors}}
- {{.Title}} — {{.Value}}% (до {{.Weight}} б.){{end}}
{{end}}
## Ключевые метрики

| Метрика | Значение | Прошлый период | Изменение | Оценка |
|---|---:|---:|---:|---|
{{range .Trends}}{{if or .Current (deliveryMetric .Key)}}| {{.Title}} | {{num .Current}} {{.Unit}} | {{num .Previous}} | {{delta .DeltaPct}} | {{verdict .Verdict}} |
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
- **{{severity .Severity}}: {{.Title}}.** {{.Advice}}{{end}}
{{end}}
## Вклад разработчиков

| Разработчик | Коммиты | Акт. дни | Медиана коммита | С тестами | MR | Lead time | Ревью | Задачи |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
{{range .Snapshot.Authors}}| {{.Name}} | {{.Commits}} | {{.ActiveDays}} | {{num .MedianCommitSize}} | {{pct .TestRatio}} | {{.MRMerged}} | {{hours .MRLeadTimeMedianH}} | {{.ReviewsGiven}} | {{.IssuesClosed}} |
{{end}}
{{with .Contribution.Scores}}
## Баллы Zerocracy

| Разработчик | Баллы | Доля |
|---|---:|---:|
{{range .}}| {{.Name}} | {{.Points}} | {{.Share}}% |
{{end}}{{end}}
{{with .Snapshot.Hotspots}}
## Горячие точки кода

| Файл | Изменений | Строк | Авторов |
|---|---:|---:|---:|
{{range .}}| `{{.Path}}` | {{.Changes}} | {{.Churn}} | {{.Authors}} |
{{end}}{{end}}
**Bus factor:** {{.Snapshot.Summary.BusFactor}} (активных файлов: {{.Snapshot.Summary.FilesTracked}})
{{with .Suggestions}}
## Распределение открытых задач
{{range .}}{{$c := index .Candidates 0}}
- #{{.IssueIID}} {{.Title}} → **{{$c.Name}}** ({{$c.Reason}}){{end}}
{{end}}
---
_Методика: merge-коммиты и vendor/lock/сгенерированные файлы исключены, для длительностей — медианы, строки кода — только контекст. Формулы — docs/metrics.md._
