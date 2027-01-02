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

// Comparable checks that both periods have the same measured factors and weights.
func (s *QualityScore) Comparable(other *QualityScore) bool {
	if s == nil || other == nil || len(s.Factors) != len(other.Factors) {
		return false
	}
	for i, f := range s.Factors {
		if f.Title != other.Factors[i].Title || f.Weight != other.Factors[i].Weight {
			return false
		}
	}
	return true
}

// AssessQuality учитывает только показатели, для которых есть данные.
// AssessQuality is the legacy archival formula; new reports use AssessSnapshotQuality.
func AssessQuality(s metrics.Summary) *QualityScore {
	var factors []QualityFactor
	add := func(title string, weight int, raw *float64, invert bool) {
		if raw == nil {
			return
		}
		value := min(100, max(0, *raw))
		if invert {
			value = 100 - value
		}
		factors = append(factors, QualityFactor{title, weight, value})
	}
	add("Выпуски без регрессий и откатов за 14 дней", 40, s.Regression14Share, true)
	add("MR с ревью", 30, s.ReviewCoverage, false)
	add("Коммиты с изменениями тестов", 15, s.TestRatio, false)
	add("Коммиты до 500 строк", 10, s.LargeCommitShare, true)
	add("Связь с задачами", 5, s.IssueLinkShare, false)
	return QualityFromFactors(factors)
}

// QualityFromFactors округляет средневзвешенный процент только после деления.
// Сохранённые факторы позволяют показать архивный отчёт на той же шкале.
func QualityFromFactors(factors []QualityFactor) *QualityScore {
	var sum float64
	var total int
	for _, factor := range factors {
		sum += factor.Value * float64(factor.Weight)
		total += factor.Weight
	}
	if total == 0 {
		return nil
	}
	return &QualityScore{Points: int(math.Round(sum / float64(total))), Maximum: 100, Factors: factors}
}

// MinimumQualitySample is a display threshold, not proof of statistical significance.
const MinimumQualitySample = 10

// AssessSnapshotQuality reports observed release stability and review practice only.
// No numerical rating is returned with either missing/small cohort.
// It deliberately excludes commit count, size, message references and test-file touches.
func AssessSnapshotQuality(s metrics.Snapshot) *QualityScore {
	if s.Delivery.MatureChanges < MinimumQualitySample || s.Summary.MRMerged < MinimumQualitySample ||
		s.Summary.Regression14Share == nil || s.Summary.ReviewCoverage == nil || s.ReviewUnknownMR > 0 {
		return nil
	}
	return QualityFromFactors([]QualityFactor{
		{"Выпуски без зарегистрированных регрессий и откатов за 14 дней", 40, 100 - min(100, max(0, *s.Summary.Regression14Share))},
		{"Влитые MR с независимым ревью", 30, min(100, max(0, *s.Summary.ReviewCoverage))},
	})
}
