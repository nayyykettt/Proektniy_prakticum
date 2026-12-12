package analysis

import (
	"math"

	"teampulse/internal/metrics"
)

type QualityFactor struct {
	Title  string  `json:"title"`
	Weight int     `json:"weight"`
	Value  float64 `json:"value"`
}

type QualityScore struct {
	Points  int             `json:"points"`
	Maximum int             `json:"maximum"`
	Factors []QualityFactor `json:"factors"`
}

// AssessQuality сохраняет фиксированную цену каждого показателя. Пропуски
// уменьшают доступный максимум и не увеличивают вес оставшихся сигналов.
func AssessQuality(s metrics.Summary) *QualityScore {
	var score QualityScore
	var sum float64
	add := func(title string, weight int, raw *float64, invert bool) {
		if raw == nil {
			return
		}
		value := min(100, max(0, *raw))
		if invert {
			value = 100 - value
		}
		score.Factors = append(score.Factors, QualityFactor{title, weight, value})
		score.Maximum += weight
		sum += value * float64(weight) / 100
	}
	add("Выпуски без регрессий и откатов за 14 дней", 40, s.Regression14Share, true)
	add("MR с ревью", 30, s.ReviewCoverage, false)
	add("Коммиты с изменениями тестов", 15, s.TestRatio, false)
	add("Коммиты до 500 строк", 10, s.LargeCommitShare, true)
	add("Связь с задачами", 5, s.IssueLinkShare, false)
	if score.Maximum == 0 {
		return nil
	}
	score.Points = int(math.Round(sum))
	return &score
}
