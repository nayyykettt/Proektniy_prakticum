package analysis

import (
	"fmt"
	"math"
	"strings"

	"teampulse/internal/metrics"
)

// Proportion preserves the denominator even when a rounded percentage hides a rare event.
type Proportion struct {
	Count int      `json:"count"`
	Total int      `json:"total"`
	Low   *float64 `json:"low_95_pct"`
	High  *float64 `json:"high_95_pct"`
}

func proportion(count, total int) Proportion {
	r := Proportion{Count: count, Total: total}
	if total == 0 {
		return r
	}
	// Two-sided Wilson score interval for a binomial proportion.
	const z = 1.959963984540054
	n := float64(total)
	p := float64(count) / n
	center := p + z*z/(2*n)
	radius := z * math.Sqrt((p*(1-p)+z*z/(4*n))/n)
	scale := 100 / (1 + z*z/n)
	low, high := max(0, (center-radius)*scale), min(100, (center+radius)*scale)
	r.Low, r.High = &low, &high
	return r
}

func (r Proportion) String() string {
	if r.Total == 0 {
		return "Нет данных"
	}
	return fmt.Sprintf("%d из %d · %.1f%%", r.Count, r.Total, 100*float64(r.Count)/float64(r.Total))
}

func (r Proportion) Interval() string {
	if r.Low == nil || r.High == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f–%.1f%%", *r.Low, *r.High)
}

type QualitySignal struct {
	Key      string     `json:"key"`
	Title    string     `json:"title"`
	Current  Proportion `json:"current"`
	Previous Proportion `json:"previous"`
	Action   string     `json:"action"`
}

func QualityProfile(cur, prev metrics.Snapshot) []QualitySignal {
	c, p := cur.Delivery, prev.Delivery
	releases := "Проверьте полноту журнала выпусков и инцидентов."
	if c.Regressions+c.PendingIncidents > 0 {
		releases = "Разберите причину последнего сбоя и добавьте проверку на его повторение."
	}
	if c.PendingChanges > 0 {
		releases += fmt.Sprintf(" Окно 14 дней ещё открыто у %d, из них уже со сбоем — %d.", c.PendingChanges, c.PendingIncidents)
	}
	response := "Отмечайте готовность и первый содержательный ответ в журнале поставки."
	if age := cur.Summary.OldestUnansweredH; age != nil {
		response = fmt.Sprintf("Самый старый запрос без ответа ждёт %.1f ч. Проверьте его статус и назначьте ревьюера.", *age)
	} else if c.ReviewsReady > 0 {
		response = "Сверьте время ответа с договорённостью команды."
	}
	if n := c.ReviewsReady - c.ReviewsMature; n > 0 {
		response += fmt.Sprintf(" Меньше суток наблюдения у %d.", n)
	}
	review := "Проверьте загрузку формальных ревью провайдера."
	if cur.Summary.MRMerged > 0 {
		review = "Учитывается формальное решение независимого участника по актуальной ревизии, не обычный комментарий. Решение о доработке не равно одобрению."
	}
	if len(cur.UnreviewedExamples) > 0 {
		var ids []string
		for _, id := range cur.UnreviewedExamples {
			ids = append(ids, fmt.Sprintf("!%d", id))
		}
		review = "Проверьте MR без формального ревью текущей ревизии до слияния · " + strings.Join(ids, ", ") + ". Было ли парное ревью?"
	}
	reviewProportion := func(s metrics.Snapshot) Proportion {
		if s.Summary.ReviewCoverage == nil || s.ReviewUnknownMR > 0 {
			return Proportion{}
		}
		return proportion(s.ReviewedMR, s.Summary.MRMerged)
	}
	return []QualitySignal{
		{"regression_14_share", "Регрессии и откаты за 14 дней", proportion(c.Regressions, c.MatureChanges), proportion(p.Regressions, p.MatureChanges), releases},
		{"review_within_day_share", "Ответ за 24 часа", proportion(c.ReviewsWithinDay, c.ReviewsMature), proportion(p.ReviewsWithinDay, p.ReviewsMature), response},
		{"review_coverage", "MR с формальным независимым ревью", reviewProportion(cur), reviewProportion(prev), review},
		{"test_ratio", "Коммиты с изменениями тестов", proportion(cur.CommitsWithTests, cur.EligibleCommits), proportion(prev.CommitsWithTests, prev.EligibleCommits), "Сверьте с результатами CI. Изменение тестового файла не подтверждает прохождение тестов."},
	}
}
