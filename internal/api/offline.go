package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"teampulse/internal/analysis"
	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/httpx"
	"teampulse/internal/metrics"
)

const maxOfflineBytes = 16 << 20

var errOfflineSize = errors.New("слишком большой срез, выберите меньшую глубину истории")

// Не отправляем модели проекта и ответа Git-провайдера целиком. В частности,
// адрес репозитория, ошибки импорта, описания PR и журнал действий остаются на сервере.
type offlineSnapshot struct {
	Project struct {
		ID         int64      `json:"id"`
		Name       string     `json:"name"`
		Repository string     `json:"repository"`
		Branch     string     `json:"branch"`
		Status     string     `json:"sync_status"`
		LastSync   *time.Time `json:"last_sync_at"`
	} `json:"project"`
	Days    int             `json:"days"`
	From    string          `json:"from"`
	To      string          `json:"to"`
	Commits []offlineCommit `json:"commits"`
	Authors []offlineAuthor `json:"authors"`
	Teams   []offlineTeam   `json:"teams"`
	Metrics struct {
		Summary  metrics.Summary        `json:"summary"`
		Quality  *analysis.QualityScore `json:"quality"`
		Hotspots []metrics.Hotspot      `json:"hotspots"`
		Authors  []metrics.AuthorStats  `json:"authors"`
	} `json:"metrics"`
	Recommendations []analysis.Recommendation `json:"recommendations"`
	Pulls           struct {
		Rows     []offlinePull
		People   map[string]*app.Reviewer
		Updated  time.Time
		Provider string
	} `json:"pulls"`
}

type offlineAuthor struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type offlineTeam struct {
	ID      int64   `json:"id"`
	Name    string  `json:"name"`
	Members []int64 `json:"members"`
}

type offlineCommit struct {
	Hash    string        `json:"hash"`
	Date    time.Time     `json:"date"`
	Subject string        `json:"subject"`
	Author  int64         `json:"author"`
	Files   []offlineFile `json:"files"`
}

type offlineFile struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
}

type offlinePull struct {
	domain.MergeRequest
	HeadSHA, Status, Level           string
	Active, Draft, FilesOK, EventsOK bool
	Assigned                         []string
	Ranking                          []app.Candidate
	Changes                          []domain.FileChange
	Events                           []domain.ReviewEvent
	Times                            map[string]float64
}

func (h *Handler) offline(w http.ResponseWriter, r *http.Request) {
	id, err := httpx.PathID(r, "id")
	if err != nil {
		h.fail(w, err)
		return
	}
	days := 30
	if raw := r.URL.Query().Get("days"); raw != "" {
		days, err = strconv.Atoi(raw)
		if err != nil || !slices.Contains([]int{7, 30, 90, 365}, days) {
			httpx.JSONError(w, http.StatusBadRequest, "период: 7, 30, 90 или 365 дней")
			return
		}
	}
	ctx := r.Context()
	var snapshot offlineSnapshot
	err = h.App.Store.StableRead(ctx, func() error {
		return snapshot.load(ctx, h.App, id, days, time.Now().UTC())
	})
	if errors.Is(err, errOfflineSize) {
		httpx.JSONError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	body, err := json.Marshal(snapshot)
	if err != nil {
		h.fail(w, err)
		return
	}
	if len(body) > maxOfflineBytes {
		httpx.JSONError(w, http.StatusRequestEntityTooLarge, errOfflineSize.Error())
		return
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(body)
}

func (s *offlineSnapshot) load(ctx context.Context, a *app.App, id int64, days int, now time.Time) error {
	if a.IsRunning(id) {
		return domain.ErrSyncActive
	}
	p := app.DefaultPeriod(days, now)
	ok, err := a.Store.FitsOfflineWindow(ctx, id, p, 25000, 150000)
	if err != nil {
		return err
	}
	if !ok {
		return errOfflineSize
	}
	s.Days, s.From, s.To = days, p.From.Format(time.DateOnly), now.Format(time.DateOnly)
	logins := map[string]int64{}
	d, err := a.AnalyzeWithHistory(ctx, id, p, app.Scope{}, func(ds *domain.Dataset) {
		s.Authors = make([]offlineAuthor, 0, len(ds.Authors))
		for aid, au := range ds.Authors {
			if metrics.IsBot(au) {
				continue
			}
			s.Authors = append(s.Authors, offlineAuthor{aid, displayName(au.Name)})
			if au.Login != "" {
				logins[strings.ToLower(au.Login)] = aid
			}
		}
		slices.SortFunc(s.Authors, func(x, y offlineAuthor) int {
			return cmp.Or(strings.Compare(x.Name, y.Name), cmp.Compare(x.ID, y.ID))
		})
		s.Commits = []offlineCommit{}
		for _, c := range ds.Commits {
			if c.IsMerge || !p.Contains(c.AuthoredAt) {
				continue
			}
			item := offlineCommit{c.SHA, c.AuthoredAt, offlineSubject(c.Message), c.AuthorID, []offlineFile{}}
			for _, f := range c.Files {
				if !f.Excluded {
					item.Files = append(item.Files, offlineFile{f.Path, f.Additions, f.Deletions})
				}
			}
			s.Commits = append(s.Commits, item)
		}
	})
	if err != nil {
		return err
	}
	if d.Project.SyncStatus == domain.SyncRunning {
		return domain.ErrSyncActive
	}
	s.Project.ID, s.Project.Name, s.Project.Branch = id, d.Project.Name, d.Project.Branch
	s.Project.Status, s.Project.LastSync = d.Project.SyncStatus, d.Project.LastSyncAt
	if u, err := url.Parse(d.Project.RepoURL); err == nil {
		s.Project.Repository = strings.TrimSuffix(path.Base(strings.ReplaceAll(u.Path, `\`, "/")), ".git")
	}
	s.Metrics.Summary = d.Snapshot.Summary
	s.Metrics.Quality = d.Quality
	s.Metrics.Hotspots = d.Snapshot.Hotspots
	s.Metrics.Authors = d.Snapshot.Authors
	for i, au := range s.Metrics.Authors {
		s.Metrics.Authors[i].Email = ""
		s.Metrics.Authors[i].Name = displayName(au.Name)
	}
	s.Recommendations = d.Recommendations
	teams, err := a.Store.ListTeams(ctx, id)
	if err != nil {
		return err
	}
	s.Teams = make([]offlineTeam, 0, len(teams))
	for _, t := range teams {
		s.Teams = append(s.Teams, offlineTeam{t.ID, t.Name, t.MemberIDs})
	}
	board, err := a.ReviewPeriod(ctx, id, now, days)
	if err != nil {
		return err
	}
	s.Pulls.Rows = []offlinePull{}
	s.Pulls.People, s.Pulls.Provider, s.Pulls.Updated = board.People, board.Provider, board.Updated
	for _, person := range board.People {
		person.Name = displayName(person.Name)
	}
	for _, row := range board.Rows {
		if row.State != "opened" && !p.Contains(row.CreatedAt) {
			continue
		}
		item := offlinePull{
			MergeRequest: row.MergeRequest, HeadSHA: row.HeadSHA, Status: row.Status, Level: row.Level,
			Active: row.Active, Draft: row.Draft, FilesOK: row.FilesOK, EventsOK: row.EventsOK,
			Assigned: row.Assigned, Ranking: row.Ranking, Times: row.Times, Events: row.Events,
		}
		item.Title, item.AuthorName = offlineSubject(item.Title), displayName(item.AuthorName)
		if item.AuthorID == 0 {
			item.AuthorID = logins[strings.ToLower(item.AuthorLogin)]
		}
		for i := range item.Reviews {
			item.Reviews[i].AuthorName = displayName(item.Reviews[i].AuthorName)
		}
		for i := range item.Events {
			item.Events[i].URL = ""
		}
		for _, f := range row.Changes {
			if !f.Excluded {
				item.Changes = append(item.Changes, f.FileChange)
			}
		}
		s.Pulls.Rows = append(s.Pulls.Rows, item)
	}
	return nil
}

// Имя автора при импорте может быть заполнено его адресом.
func displayName(name string) string {
	if left, _, ok := strings.Cut(name, "@"); ok && left != "" {
		return left
	}
	return name
}

var sensitiveSubject = regexp.MustCompile(`(?i)(https?://|bearer\s+|gh[pousr]_|github_pat_|glpat-|(?:token|secret|passw(?:or)?d|api[_-]?key)\s*[:=])`)

func offlineSubject(message string) string {
	line, _, _ := strings.Cut(message, "\n")
	if sensitiveSubject.MatchString(line) {
		return "Заголовок скрыт"
	}
	runes := []rune(strings.TrimSpace(line))
	return string(runes[:min(len(runes), 240)])
}
