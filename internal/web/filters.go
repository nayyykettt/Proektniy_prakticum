package web

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
)

// Filter — выбранные на странице период и команда.
type Filter struct {
	From, To string
	TeamID   int64
	Preset   int
	Presets  []int
}

func (f Filter) Query() string {
	q := url.Values{}
	if f.From != "" {
		q.Set("from", f.From)
	}
	if f.To != "" {
		q.Set("to", f.To)
	}
	if f.TeamID != 0 {
		q.Set("team", strconv.FormatInt(f.TeamID, 10))
	}
	return q.Encode()
}

// projectLinks хранит ссылки одной страницы с общим периодом и командой.
// Для настроек и форм без выбранного периода используются короткие адреса.
type projectLinks struct {
	Overview, Analytics, Team, Graph, Board, Reports, Delivery string
}

func (f Filter) projectLinks(projectID int64) projectLinks {
	base := "/projects/" + strconv.FormatInt(projectID, 10)
	query, view := "", "?view="
	if encoded := f.Query(); encoded != "" {
		query = "?" + encoded
		view = query + "&view="
	}
	return projectLinks{
		Overview:  base + query,
		Analytics: base + view + "analytics",
		Team:      base + view + "team",
		Graph:     base + "/graph" + query,
		Board:     base + "/board" + query,
		Reports:   base + "/reports" + query,
		Delivery:  base + "/delivery" + query,
	}
}

func parseFilter(r *http.Request) (Filter, domain.Period, error) {
	return parseDashboardFilter(r.URL.Query(), 0)
}

func parseDashboardFilter(q url.Values, authorID int64) (Filter, domain.Period, error) {
	f := Filter{Presets: []int{7, 30, 84, 90, 180, 365}}
	now := time.Now()
	var p domain.Period
	var err error
	if days, _ := strconv.Atoi(q.Get("days")); days > 0 && days <= 1830 {
		f.Preset = days
		p = app.DefaultPeriod(days, now)
	} else if q.Get("from") != "" || q.Get("to") != "" {
		p, err = app.ParsePeriod(q.Get("from"), q.Get("to"), now)
	} else {
		f.Preset = 30
		p = app.DefaultPeriod(30, now)
	}
	f.From = p.From.Format("2006-01-02")
	f.To = p.To.Add(-time.Second).Format("2006-01-02")
	if err == nil && authorID == 0 {
		f.TeamID, err = httpx.ParseTeamID(q.Get("team"))
	}
	return f, p, err
}
