package analysis

import (
	"math"

	"teampulse/internal/metrics"
)

type QualityFactor struct {
	Title  string
	Weight int
}

type QualityScore struct {
	Points  int
	Factors []QualityFactor
}

// AssessQuality рассчитывает взвешенную оценку 0–100 по метрикам с данными.
func AssessQuality(s metrics.Summary) *QualityScore {
	criteria := []struct {
		factor QualityFactor
		value  *float64
		invert bool
	}{
		{QualityFactor{"Коммиты с тестами", 30}, s.TestRatio, false},
		{QualityFactor{"MR с ревью", 25}, s.ReviewCoverage, false},
		{QualityFactor{"Качество сообщений", 15}, s.MessageQuality, false},
		{QualityFactor{"Строки без переделок", 15}, s.ReworkRate, true},
		{QualityFactor{"Коммиты до 500 строк", 10}, s.LargeCommitShare, true},
		{QualityFactor{"Связь с задачами", 5}, s.IssueLinkShare, false},
	}
	var score QualityScore
	var sum float64
	var totalWeight int
	for _, criterion := range criteria {
		if criterion.value == nil {
			continue
		}
		value := min(100, max(0, *criterion.value))
		if criterion.invert {
			value = 100 - value
		}
		score.Factors = append(score.Factors, criterion.factor)
		totalWeight += criterion.factor.Weight
		sum += value * float64(criterion.factor.Weight)
	}
	if totalWeight == 0 {
		return nil
	}
	score.Points = int(math.Round(sum / float64(totalWeight)))
	return &score
}
