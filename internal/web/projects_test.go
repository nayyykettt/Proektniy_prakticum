package web

import (
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestRepositoryLabel(t *testing.T) {
	for _, tc := range []struct {
		source, provider, platform, repo string
	}{
		{"https://github.com/team/api.git", domain.ProviderNone, "GitHub", "team/api"},
		{"https://WWW.GitHub.Com/team/api/", "", "GitHub", "team/api"},
		{"https://github.com.example.org/dev/api.git", "", "Git", "dev/api"},
		{"https://git.example.org/org/sub/app.git/", domain.ProviderT1Code, "Т1 Код", "org/sub/app"},
		{"https://github.com/dev/app.git", domain.ProviderT1Code, "Т1 Код", "dev/app"},
		{"https://git.example.org/", "", "Git", "git.example.org"},
		{"https://git.example.org/team/my%20app.git", "", "Git", "team/my app"},
		{"/repos/tools#1.git", "", "Git", "tools#1"},
		{"file:///repos/100% тест/", "", "Git", "100% тест"},
	} {
		t.Run(tc.source+"/"+tc.provider, func(t *testing.T) {
			platform, repo := repositoryLabel(domain.Project{RepoURL: tc.source, Provider: tc.provider})
			if platform != tc.platform || repo != tc.repo {
				t.Errorf("получено %q, %q, ожидалось %q, %q", platform, repo, tc.platform, tc.repo)
			}
		})
	}
}

func TestCommitBars(t *testing.T) {
	start := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	if bars := commitBars(start, nil); len(bars) != 0 {
		t.Fatalf("пустая история должна отображаться без графика, получено %v", bars)
	}
	counts := make([]int, catalogWeeks)
	counts[1], counts[2], counts[catalogWeeks-1] = 1, 500, 1000
	bars := commitBars(start, counts)
	if len(bars) != catalogWeeks {
		t.Fatalf("получено %d столбцов, ожидалось %d", len(bars), catalogWeeks)
	}
	for i, bar := range bars {
		if bar.Date != start.AddDate(0, 0, 7*i) || bar.Count != counts[i] {
			t.Errorf("неверные данные недели %d: %+v", i, bar)
		}
		if bar.X < 0 || bar.X+17 > 330 || (i > 0 && bar.X < bars[i-1].X+17) {
			t.Errorf("столбец %d выходит за пределы графика или перекрывает соседний: %+v", i, bar)
		}
	}
	// Пустые недели, один коммит на фоне тысячи, половина пика и пик.
	for _, tc := range []struct{ week, top, left int }{
		{0, 180, 180}, {1, 176, 178}, {2, 90, 100}, {catalogWeeks - 1, 0, 10},
	} {
		if bar := bars[tc.week]; bar.Top != tc.top || bar.Left != tc.left {
			t.Errorf("неверная высота столбца %d: %+v", tc.week, bar)
		}
	}
}
