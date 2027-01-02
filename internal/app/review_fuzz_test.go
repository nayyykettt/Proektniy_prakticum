package app

import (
	"slices"
	"strconv"
	"testing"
)

func FuzzReviewerBalance(f *testing.F) {
	f.Add([]byte{0, 0, 0, 1, 1, 1, 2, 5, 7, 8, 4, 3}, uint8(4))
	f.Add([]byte{1, 1, 1, 1, 1, 1, 1, 1, 1}, uint8(0))
	f.Fuzz(func(t *testing.T, raw []byte, gap uint8) {
		if len(raw) > 768 {
			return
		}
		var list []Choice
		for i := 0; i+2 < len(raw); i += 3 {
			c := Choice{Login: strconv.Itoa(i), Skill: float64(raw[i]), Relative: float64(raw[i+1]), Previous: raw[i+2]&1 != 0}
			if raw[i+2]&2 != 0 {
				c.Reason = "unavailable"
			}
			list = append(list, c)
		}
		reversed := slices.Clone(list)
		slices.Reverse(reversed)
		balance(list, float64(gap))
		balance(reversed, float64(gap))
		if !slices.Equal(list, reversed) {
			t.Fatal("selection depends on iteration order")
		}
		seen := map[string]bool{}
		blocked := false
		for _, c := range list {
			if seen[c.Login] || blocked && c.Reason == "" {
				t.Fatal("duplicate or blocked choice ahead of available user")
			}
			seen[c.Login] = true
			blocked = c.Reason != ""
		}
	})
}
