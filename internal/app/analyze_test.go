package app

import (
	"testing"
	"time"
)

func TestReportPeriodUsesUTCDay(t *testing.T) {
	// По местному календарю у сервера уже или ещё другой год.
	for _, now := range []time.Time{
		time.Date(2027, 1, 1, 1, 0, 0, 0, time.FixedZone("UTC+5", 5*3600)),
		time.Date(2026, 12, 31, 23, 0, 0, 0, time.FixedZone("UTC-5", -5*3600)),
	} {
		want := DefaultPeriod(30, now.UTC())
		got, err := ParsePeriod("", "", now)
		if err != nil || got != want || !got.Contains(now) {
			t.Errorf("при %s период по умолчанию %v, ожидался %v, ошибка %v", now, got, want, err)
		}
		explicit, err := ParsePeriod("", now.UTC().Format(time.DateOnly), now)
		if err != nil || explicit != want {
			t.Errorf("период с указанным концом %v, ожидался %v, ошибка %v", explicit, want, err)
		}
	}
}
