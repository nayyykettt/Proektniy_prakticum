package metrics

// Direction — какое изменение метрики считается улучшением.
type Direction string

const (
	HigherBetter Direction = "higher"
	LowerBetter  Direction = "lower"
	Neutral      Direction = "neutral"
)

// Definition — описание метрики для UI (подсказка «как считается») и отчётов.
type Definition struct {
	Key         string    `json:"key"`
	Title       string    `json:"title"`
	Unit        string    `json:"unit"`
	Better      Direction `json:"better"`
	Description string    `json:"description"`
	Group       string    `json:"group"`
}

// Definitions — все ключевые метрики. Порядок = порядок вывода на дашборде.
var Definitions = []Definition{
	{"accepted_per_team_week", "Принятые задачи за командо-неделю", "за нед.", Neutral, "Принятые карточки на 7 календарных дней фактического наблюдения в выбранном периоде. В недельной таблице каждая карточка учитывается один раз по дате приёмки. Сравнивайте с учётом типа, размера и состава команды.", DeliveryGroup},
	{"acceptance_median_h", "Время от начала работы до приёмки (медиана)", "ч", Neutral, "Календарные часы от первого перевода задачи в работу или отметки начала до приёмки. Задачи без отметки начала исключаются.", DeliveryGroup},
	{"acceptance_p85_h", "Время от начала работы до приёмки (p85)", "ч", Neutral, "85-й перцентиль календарных часов от первого начала работы до приёмки.", DeliveryGroup},
	{"human_review_median_h", "Ожидание человеческого ревью (медиана)", "ч", Neutral, "От готовности PR/MR до первого зафиксированного ответа другого человека по существу. Запросы группируются по дате готовности.", DeliveryGroup},
	{"human_review_p85_h", "Ожидание ревью (p85)", "ч", Neutral, "85-й перцентиль ожидания среди запросов с ответом. Сверяйте с очередью без ответа.", DeliveryGroup},
	{"review_within_day_share", "Ответ за 24 часа", "%", Neutral, "Первый ответ другого человека за 24 календарных часа. В знаменателе все запросы с полными сутками наблюдения, включая оставшиеся без ответа.", DeliveryGroup},
	{"oldest_unanswered_h", "Самое долгое ожидание ответа", "ч", Neutral, "Возраст самого раннего запроса без ответа на момент расчёта среди готовых в периоде.", DeliveryGroup},
	{"reviews_unanswered", "Запросы ревью без ответа", "", Neutral, "Число PR/MR из выборки, у которых на момент расчёта ещё нет зафиксированного человеческого ответа по существу.", DeliveryGroup},
	{"person_hours_per_task", "Человеко-часы на принятую задачу", "чел.-ч", Neutral, "Среднее по принятым задачам с подтверждённым журналом. Для каждой задачи суммируются фактические часы всех участников на разработку, ревью и исправления. Пересечения интервалов одного участника учитываются один раз.", DeliveryGroup},
	{"regression_14_share", "Регрессии в первые 14 дней", "%", Neutral, "Доля зарегистрированных выпущенных изменений с подтверждённой регрессией или откатом в течение 14 дней. Учитываются выпуски с завершённым окном наблюдения.", DeliveryGroup},
	{"commits", "Коммиты", "", Neutral, "Число коммитов за период без merge-коммитов. Контекстная метрика — не мера продуктивности сама по себе.", "Поток"},
	{"active_days", "Активные человеко-дни", "", Neutral, "Сумма по разработчикам числа дней, в которые был хотя бы один коммит (по часовому поясу автора).", "Поток"},
	{"commits_per_active_day", "Коммитов на активный день", "", Neutral, "Коммиты / активные человеко-дни. Показывает ритм работы мелкими шагами.", "Поток"},
	{"mr_merged", "Смёрдженные MR", "", Neutral, "Число merge request, влитых за период (throughput).", "Поток"},
	{"mr_lead_time_median_h", "Lead time MR (медиана)", "ч", LowerBetter, "Медиана времени от создания MR до влития. Медиана устойчива к единичным «зависшим» MR.", "Поток"},
	{"mr_lead_time_p85_h", "Lead time MR (p85)", "ч", LowerBetter, "85-й перцентиль lead time — «почти худший» типичный случай.", "Поток"},
	{"first_review_median_h", "Время до первого ревью", "ч", LowerBetter, "Медиана времени от создания MR до первого комментария другого человека до слияния включительно.", "Поток"},
	{"issues_closed", "Закрытые задачи", "", Neutral, "Задачи, закрытые за период.", "Поток"},
	{"issue_cycle_median_h", "Cycle time задачи", "ч", LowerBetter, "Медиана времени от создания до закрытия задачи.", "Поток"},
	{"median_commit_size", "Размер коммита (медиана)", "строк", LowerBetter, "Медиана добавленных+удалённых строк на коммит, без vendor/lock/сгенерированных файлов. Маленькие коммиты проще ревьюить и откатывать.", "Качество"},
	{"large_commit_share", "Доля больших коммитов", "%", Neutral, "Доля коммитов больше 500 строк.", "Качество"},
	{"median_mr_size", "Размер MR (медиана)", "строк", LowerBetter, "Медиана добавленных+удалённых строк в влитых MR.", "Качество"},
	{"large_mr_share", "Доля больших MR", "%", Neutral, "Доля влитых MR больше 400 строк — после этого порога качество ревью резко падает.", "Качество"},
	{"rework_rate", "Rework rate", "%", Neutral, "Доля изменённых строк в файлах, которые тот же автор уже менял за последние 21 день (доработка «свежего» кода).", "Качество"},
	{"test_ratio", "Коммиты с изменениями тестовых файлов", "%", Neutral, "Доля коммитов с хотя бы одним учитываемым файлом, затрагивающих тестовые файлы (*_test.go, tests/, *.spec.ts и т.п.).", "Качество"},
	{"message_quality", "Качество сообщений", "%", Neutral, "Доля коммитов с информативным сообщением: Conventional Commits или тема 10–100 символов, не «fix»/«wip».", "Качество"},
	{"issue_link_share", "Связь с задачами", "%", Neutral, "Доля коммитов со ссылкой на задачу (#12, PROJ-34); связь с фактическим результатом отдельно не подтверждается.", "Качество"},
	{"review_coverage", "Покрытие ревью", "%", HigherBetter, "Доля влитых MR с формальным решением независимого участника по актуальной ревизии до слияния. Решение не обязательно означает одобрение. Если данные неполны, доля не показана.", "Качество"},
	{"bus_factor", "Bus factor", "", Neutral, "Оценка концентрации: минимальное число вероятных основных участников, связанных с более чем половиной активных файлов. Ноль означает недостаток однозначных данных. Не доказывает фактические знания.", "Команда"},
	{"reviews_given", "Проведено ревью", "", Neutral, "Число MR, в ревью которых участвовали разработчики.", "Команда"},
	{"off_hours_share", "Работа вне рабочего времени", "%", Neutral, "Доля коммитов в будни вне рабочего интервала (по местному времени автора). Сигнал переработок.", "Команда"},
	{"weekend_share", "Работа в выходные", "%", Neutral, "Доля коммитов в субботу и воскресенье.", "Команда"},
}

// DefinitionByKey возвращает описание метрики.
func DefinitionByKey(key string) (Definition, bool) {
	for _, d := range Definitions {
		if d.Key == key {
			return d, true
		}
	}
	return Definition{}, false
}

// Value достаёт значение метрики из Summary по ключу. ok=false — нет данных.
func (s Summary) Value(key string) (float64, bool) {
	ints := map[string]int{
		"commits": s.Commits, "active_days": s.ActiveDays, "mr_merged": s.MRMerged,
		"issues_closed": s.IssuesClosed, "bus_factor": s.BusFactor, "reviews_given": s.ReviewsGiven,
	}
	if v, ok := ints[key]; ok {
		if key == "bus_factor" && v == 0 {
			return 0, false
		}
		return float64(v), true
	}
	ptrs := map[string]*float64{
		"accepted_per_team_week": s.AcceptedPerTeamWeek, "acceptance_median_h": s.AcceptanceMedianH,
		"acceptance_p85_h": s.AcceptanceP85H, "human_review_median_h": s.HumanReviewMedianH,
		"human_review_p85_h": s.HumanReviewP85H, "review_within_day_share": s.ReviewWithinDayShare, "oldest_unanswered_h": s.OldestUnansweredH,
		"reviews_unanswered": s.ReviewsUnanswered, "person_hours_per_task": s.PersonHoursPerTask,
		"regression_14_share":    s.Regression14Share,
		"commits_per_active_day": s.CommitsPerActiveDay, "mr_lead_time_median_h": s.MRLeadTimeMedianH,
		"mr_lead_time_p85_h": s.MRLeadTimeP85H, "first_review_median_h": s.FirstReviewMedianH,
		"issue_cycle_median_h": s.IssueCycleMedianH, "median_commit_size": s.MedianCommitSize,
		"large_commit_share": s.LargeCommitShare, "median_mr_size": s.MedianMRSize, "large_mr_share": s.LargeMRShare,
		"rework_rate": s.ReworkRate, "test_ratio": s.TestRatio, "message_quality": s.MessageQuality,
		"issue_link_share": s.IssueLinkShare, "review_coverage": s.ReviewCoverage,
		"off_hours_share": s.OffHoursShare, "weekend_share": s.WeekendShare,
	}
	if p := ptrs[key]; p != nil {
		return *p, true
	}
	return 0, false
}
