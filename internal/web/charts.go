package web

import (
	"fmt"
	"math"
	"strings"

	"teampulse/internal/analysis"
	"teampulse/internal/metrics"
	"teampulse/internal/report"
)

// KPI — плитка ключевой метрики.
type KPI struct {
	Title, Value, Unit, Delta, Verdict, VerdictText, Description string
}

// HeatRow — строка тепловой карты.
type HeatRow struct {
	Day   string
	Cells []HeatCell
}

// HeatCell — ячейка тепловой карты.
type HeatCell struct {
	Count, Level int
	Title        string
}

// ChartData — данные графиков (вставляются в страницу как JSON).
type ChartData struct {
	Weeks    []string   `json:"weeks"`
	Commits  []int      `json:"commits"`
	Lead     []*float64 `json:"lead"`
	MRMerged []int      `json:"mr_merged"`
}

// MetricRow — строка полной таблицы метрик.
type MetricRow struct {
	analysis.Trend
	Description string
	Group       string
}

func authorKPIs(d *report.Data) []KPI {
	keys := []string{"commits", "active_days", "median_commit_size", "test_ratio", "message_quality", "rework_rate", "off_hours_share", "bus_factor"}
	if d.Snapshot.HasProviderData {
		keys = []string{"commits", "mr_merged", "mr_lead_time_median_h", "first_review_median_h", "review_coverage", "test_ratio", "rework_rate", "bus_factor"}
	}
	keys[len(keys)-1] = "reviews_given"
	return metricTiles(d, keys)
}

func metricTiles(d *report.Data, keys []string) []KPI {
	byKey := map[string]analysis.Trend{}
	for _, t := range d.Trends {
		byKey[t.Key] = t
	}
	out := make([]KPI, 0, len(keys))
	for _, k := range keys {
		t := byKey[k]
		def, _ := metrics.DefinitionByKey(k)
		value, unit := splitUnit(formatValue(t.Unit, t.Current))
		out = append(out, KPI{
			Title: def.Title, Value: value, Unit: unit, Delta: report.Delta(t.DeltaPct),
			Verdict: string(t.Verdict), VerdictText: verdictShort(t.Verdict), Description: def.Description,
		})
	}
	return out
}

func metricRows(trends []analysis.Trend) []MetricRow {
	rows := make([]MetricRow, 0, len(trends))
	for _, t := range trends {
		def, _ := metrics.DefinitionByKey(t.Key)
		rows = append(rows, MetricRow{Trend: t, Description: def.Description, Group: def.Group})
	}
	return rows
}

var weekdays = []string{"Пн", "Вт", "Ср", "Чт", "Пт", "Сб", "Вс"}

// splitUnit отделяет единицу измерения от числа: «18.4 ч» → «18.4», «ч»; «87%» → «87», «%».
func splitUnit(s string) (string, string) {
	if v, ok := strings.CutSuffix(s, "%"); ok {
		return v, "%"
	}
	if i := strings.LastIndexByte(s, ' '); i > 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

// heatmap переводит счётчики в 6 уровней последовательной шкалы (CSS-классы, без inline-стилей).
func heatmap(m [7][24]int) []HeatRow {
	maxV := 0
	for _, row := range m {
		for _, v := range row {
			maxV = max(maxV, v)
		}
	}
	rows := make([]HeatRow, 7)
	for d := range 7 {
		rows[d].Day = weekdays[d]
		for hr := range 24 {
			c := m[d][hr]
			level := 0
			if c > 0 && maxV > 0 {
				level = max(1, int(math.Ceil(float64(c)/float64(maxV)*5)))
			}
			rows[d].Cells = append(rows[d].Cells, HeatCell{Count: c, Level: level,
				Title: fmt.Sprintf("%s %02d:00 — коммитов: %d", weekdays[d], hr, c)})
		}
	}
	return rows
}

func charts(d *report.Data) ChartData {
	var c ChartData
	for _, w := range d.Snapshot.Weekly {
		c.Weeks = append(c.Weeks, w.WeekStart.Format("02.01"))
		c.Commits = append(c.Commits, w.Commits)
		c.Lead = append(c.Lead, w.MRLeadMedianH)
		c.MRMerged = append(c.MRMerged, w.MRMerged)
	}
	return c
}
