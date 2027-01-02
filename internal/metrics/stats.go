package metrics

import (
	"math"
	"slices"
	"strconv"
	"time"
)

func hours(d time.Duration) float64 { return d.Hours() }

func ptr(v float64) *float64 {
	v = math.Round(v*100) / 100
	return &v
}

func pct(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return math.Round(float64(n)/float64(d)*10000) / 100
}

// ratio — доля в процентах; nil, если знаменатель 0.
func ratio(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	return ptr(float64(n) / float64(d) * 100)
}

func ratioPlain(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	return ptr(float64(n) / float64(d))
}

func median(v []float64) *float64 { return percentile(v, 0.5) }

func percentile(v []float64, q float64) *float64 {
	return sortedPercentile(sortedCopy(v), q)
}

// medianAndP85 сортирует выборку один раз для обоих показателей отчёта.
func medianAndP85(v []float64) (*float64, *float64) {
	s := sortedCopy(v)
	return sortedPercentile(s, 0.5), sortedPercentile(s, 0.85)
}

func sortedCopy(v []float64) []float64 {
	s := slices.Clone(v)
	slices.Sort(s)
	return s
}

// sortedPercentile линейно интерполирует соседние значения упорядоченной выборки.
func sortedPercentile(s []float64, q float64) *float64 {
	if len(s) == 0 {
		return nil
	}
	pos := q * float64(len(s)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	return ptr(s[lo] + (s[hi]-s[lo])*(pos-float64(lo)))
}

func fmtID(id int64) string { return strconv.FormatInt(id, 10) }
