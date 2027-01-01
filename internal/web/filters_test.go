package web

import "testing"

func TestProjectLinks(t *testing.T) {
	for _, tc := range []struct {
		filter           Filter
		graph, analytics string
	}{
		{Filter{}, "/projects/42/graph", "/projects/42?view=analytics"},
		{Filter{TeamID: 7}, "/projects/42/graph?team=7", "/projects/42?team=7&view=analytics"},
		{Filter{To: "2026-01-31"}, "/projects/42/graph?to=2026-01-31", "/projects/42?to=2026-01-31&view=analytics"},
	} {
		links := tc.filter.projectLinks(42)
		if links.Graph != tc.graph || links.Analytics != tc.analytics {
			t.Errorf("фильтр %+v, получены ссылки %q и %q", tc.filter, links.Graph, links.Analytics)
		}
	}
}
