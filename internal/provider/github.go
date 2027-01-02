package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"teampulse/internal/retry"
	"teampulse/internal/secure"
	"teampulse/internal/telemetry"
)

type GitHub struct {
	base, token string
	client      *http.Client
	exhausted   bool
	retryAt     time.Time
}

var githubPath = regexp.MustCompile(`^/[a-zA-Z0-9_-]+/[a-zA-Z0-9_.-]+$`)

func NewGitHub(raw, token string) *GitHub {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil {
		return nil
	}
	repo := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	if !githubPath.MatchString(repo) || strings.HasSuffix(repo, "/.") || strings.HasSuffix(repo, "/..") {
		return nil
	}
	return &GitHub{base: "https://api.github.com/repos" + repo, token: token, client: secure.NewRemoteClient(false, 25*time.Second)}
}

func (g *GitHub) Observe(m *telemetry.Metrics) { m.ObserveClient("github", g.client) }

// RetryAt используется фоновым обработчиком и при точечном обновлении PR.
func (g *GitHub) RetryAt() time.Time { return g.retryAt }

func (g *GitHub) recordQuota(r *http.Response) {
	limited := r.StatusCode == http.StatusTooManyRequests || r.StatusCode == http.StatusForbidden && r.Header.Get("Retry-After") != ""
	if !limited && r.Header.Get("X-RateLimit-Remaining") != "0" {
		return
	}
	g.exhausted = true
	now := time.Now().UTC()
	g.retryAt = now.Add(time.Minute)
	if v := r.Header.Get("Retry-After"); v != "" {
		if seconds, err := strconv.ParseInt(v, 10, 32); err == nil && seconds > 0 {
			g.retryAt = now.Add(time.Duration(seconds) * time.Second)
		} else if at, err := http.ParseTime(v); err == nil && at.After(now) {
			g.retryAt = at.UTC()
		}
	}
	if r.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(r.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			if at := time.Unix(reset, 0).UTC().Add(time.Second); at.After(g.retryAt) {
				g.retryAt = at
			}
		}
	}
}

var ErrPartialPulls = errors.New("Загружена часть PR. Для продолжения нажмите «Обновить PR»")
var errQuota = errors.New("лимит API GitHub исчерпан, повторите позже или подключите токен")

func (g *GitHub) request(ctx context.Context, method, path string, input, out any) (bool, error) {
	if g.exhausted {
		return false, errQuota
	}
	var data []byte
	if input != nil {
		data, _ = json.Marshal(input)
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, g.base+path, bytes.NewReader(data))
		if err != nil {
			return false, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		if input != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if g.token != "" {
			req.Header.Set("Authorization", "Bearer "+g.token)
		}
		res, err := g.client.Do(req)
		if err != nil || res.StatusCode >= 500 {
			var hint string
			if res != nil {
				hint = res.Header.Get("Retry-After")
				res.Body.Close()
			}
			delay := retry.Delay(250*time.Millisecond<<attempt, hint)
			if attempt >= 4 || method != "GET" || delay > 30*time.Second {
				return false, errors.New("GitHub временно недоступен")
			}
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(delay):
			}
			continue
		}
		defer res.Body.Close()
		g.recordQuota(res)
		if res.StatusCode == 429 || res.StatusCode == 403 && (g.exhausted || res.Header.Get("Retry-After") != "") {
			return false, errQuota
		}
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return false, fmt.Errorf("GitHub HTTP %d: проверьте доступ к репозиторию", res.StatusCode)
		}
		if out != nil {
			if err = json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(out); err != nil {
				return false, errors.New("неполный ответ GitHub")
			}
		}
		return strings.Contains(res.Header.Get("Link"), `rel="next"`), nil
	}
}

func ghPages[T any](ctx context.Context, g *GitHub, path string, visit func(T) bool) error {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for page := 1; page <= 1000; page++ {
		var items []T
		next, err := g.request(ctx, "GET", fmt.Sprintf("%s%sper_page=100&page=%d", path, sep, page), nil, &items)
		if err != nil {
			return err
		}
		for _, item := range items {
			if !visit(item) {
				return nil
			}
		}
		if !next {
			return nil
		}
	}
	return errors.New("превышен лимит страниц GitHub")
}

type ghUser struct {
	Login, Type string
	ID          int64
}
type ghPR struct {
	Number             int
	Title, Body, State string
	HTML               string `json:"html_url"`
	Draft              bool
	Head, Base         struct{ Ref, SHA string }
	User               ghUser
	Teams              []struct{ Slug string } `json:"requested_teams"`
	Reviewers          []ghUser                `json:"requested_reviewers"`
	Created            time.Time               `json:"created_at"`
	Updated            time.Time               `json:"updated_at"`
	Merged             *time.Time              `json:"merged_at"`
	Closed             *time.Time              `json:"closed_at"`
}

func human(login, author string) bool {
	return login != "" && !strings.EqualFold(login, author) && !metrics.IsBot(domain.Author{Login: login})
}

func (g *GitHub) Pulls(ctx context.Context, old []*domain.Pull, meta *domain.PullCache) ([]*domain.Pull, error) {
	start := time.Now().UTC()
	meta.GitHub = true
	if meta.Blocked == nil {
		meta.Blocked = map[string]bool{}
	}
	byID := map[int]*domain.Pull{}
	for _, p := range old {
		byID[p.IID] = p
	}
	seen := map[int]bool{}
	collect := func(m ghPR) bool {
		if m.State == "closed" && m.Updated.Before(meta.Updated.Add(-time.Hour)) {
			return false
		}
		if seen[m.Number] {
			return true
		}
		seen[m.Number] = true
		byID[m.Number] = githubSummary(m, byID[m.Number], meta)
		return true
	}
	err := ghPages(ctx, g, "/pulls?state=open&sort=created&direction=asc", collect)
	if err == nil {
		// Недавние закрытые PR нужны для выборки времени и опыта ревью.
		cutoff := start.AddDate(0, -3, 0)
		err = ghPages(ctx, g, "/pulls?state=closed&sort=updated&direction=desc", func(m ghPR) bool { return m.Updated.After(cutoff) && collect(m) })
		if err == nil {
			meta.Updated = start
		}
	}
	list := make([]*domain.Pull, 0, len(byID))
	for _, p := range byID {
		list = append(list, p)
	}
	slices.SortFunc(list, func(a, b *domain.Pull) int {
		if (a.State == "opened") != (b.State == "opened") {
			if a.State == "opened" {
				return -1
			}
			return 1
		}
		if a.State == "opened" && (len(a.Remote) > 0) != (len(b.Remote) > 0) {
			if len(a.Remote) > 0 {
				return -1
			}
			return 1
		}
		if a.CreatedAt.Equal(b.CreatedAt) {
			return a.IID - b.IID
		}
		return a.CreatedAt.Compare(b.CreatedAt)
	})
	if err != nil {
		return list, err
	}
	if meta.Accounts == nil {
		meta.Accounts = map[string]string{}
	}
	if len(list) > 0 {
		g.identities(ctx, meta)
	}
	var incomplete error
	// Оставляем возможность запросить приоритетную карточку отдельно.
	loaded := 0
	for _, p := range list {
		if (p.FilesOK || len(p.Changes) >= 3000 && !p.MissingCommits) && p.EventsOK {
			continue
		}
		if g.token == "" && loaded >= 15 {
			return list, ErrPartialPulls
		}
		loaded++
		if err = g.details(ctx, p); err != nil {
			if ctx.Err() != nil {
				return list, errors.New("Обновление прервано по времени. Для продолжения нажмите «Обновить PR»")
			}
			if errors.Is(err, errQuota) {
				return list, err
			}
			incomplete = err
		}
	}
	return list, incomplete
}

type ghEvent struct {
	ID                  int64
	HTML_URL, Commit_ID string
	Dismissed_review    struct {
		Review_id int64
		State     string
	}
	Event, State, SHA               string
	Actor, User, Requested_reviewer ghUser
	Requested_team                  struct{ Slug string }
	Created_at, Submitted_at        time.Time
}

func (g *GitHub) details(ctx context.Context, p *domain.Pull) error {
	if !p.FilesOK {
		var files []domain.PullFile
		err := ghPages(ctx, g, fmt.Sprintf("/pulls/%d/files", p.IID), func(f struct {
			Filename, Previous_filename, Status string
			Additions, Deletions                int
		}) bool {
			files = append(files, domain.PullFile{FileChange: domain.FileChange{Path: f.Filename, PreviousPath: f.Previous_filename, Kind: f.Status, Additions: f.Additions, Deletions: f.Deletions}})
			return true
		})
		if err != nil {
			return err
		}
		p.Changes = files
		p.IndexVersion = 0
		p.FilesOK = len(files) < 3000
	}
	if !p.EventsOK {
		var events []domain.ReviewEvent
		var shas []string
		err := ghPages(ctx, g, fmt.Sprintf("/issues/%d/timeline", p.IID), func(e ghEvent) bool {
			kind, at, u := e.Event, e.Created_at, e.Actor
			key := ""
			if e.ID > 0 {
				key = fmt.Sprintf("github:%s:%d", e.Event, e.ID)
			}
			previous := ""
			switch kind {
			case "reviewed":
				at, u = e.Submitted_at, e.User
				if u.Type == "Bot" || !human(u.Login, p.AuthorLogin) || (p.ProviderAuthorID != 0 && u.ID == p.ProviderAuthorID) {
					return true
				}
				switch strings.ToUpper(e.State) {
				case "APPROVED":
					kind = "approved"
				case "CHANGES_REQUESTED":
					kind = "changes"
				case "DISMISSED":
					kind = "dismissed"
				case "COMMENTED":
					kind = "review"
				default:
					return true
				}
			case "review_dismissed":
				kind = "dismissed"
				e.ID = e.Dismissed_review.Review_id
				switch strings.ToUpper(e.Dismissed_review.State) {
				case "APPROVED":
					previous = "approved"
				case "CHANGES_REQUESTED":
					previous = "changes"
				case "COMMENTED":
					previous = "review"
				}
			case "review_requested":
				kind = "assign"
				if e.Requested_reviewer.Login == "" {
					if e.Requested_team.Slug == "" {
						return true
					}
					kind = "team-assign"
					e.Requested_reviewer.Login = e.Requested_team.Slug
				}
			case "review_request_removed":
				kind = "remove"
				if e.Requested_team.Slug != "" {
					kind = "team-remove"
					e.Requested_reviewer.Login = e.Requested_team.Slug
				}
			case "ready_for_review":
				kind = "ready"
			case "committed":
				shas = append(shas, e.SHA)
				return true
			case "convert_to_draft":
				kind = "draft"
			case "reopened":
				kind = "reopen"
			case "closed", "merged":
				kind = e.Event
			case "head_ref_force_pushed":
				kind = "revision"
			default:
				return true
			}
			if !at.IsZero() {
				events = append(events, domain.ReviewEvent{Kind: kind, EventKey: key, ActorID: u.ID, Submitted: e.Event == "reviewed", PreviousResult: previous, URL: e.HTML_URL, Commit: e.Commit_ID, ReviewID: e.ID, Actor: strings.ToLower(u.Login), Target: strings.ToLower(e.Requested_reviewer.Login), At: at.UTC()})
			}
			return true
		})
		if err != nil {
			return err
		}
		if !slices.Equal(p.CommitsSHA, shas) {
			p.IndexVersion = 0
		}
		p.Events, p.CommitsSHA, p.EventsOK = events, shas, true
		p.MissingCommits = false
	}
	return nil
}

// Проверяем набор до и после записи. Никогда не удаляем чужие параллельные назначения.
func (g *GitHub) Assign(ctx context.Context, iid int, before, after []string) error {
	if g.token == "" {
		return errors.New("нужен токен GitHub")
	}
	route := fmt.Sprintf("/pulls/%d/requested_reviewers", iid)
	verify := func(expected []string) error {
		var r struct{ Users []ghUser }
		if _, err := g.request(ctx, "GET", route, nil, &r); err != nil {
			return err
		}
		var got []string
		for _, u := range r.Users {
			if u.Type != "Bot" {
				got = append(got, strings.ToLower(u.Login))
			}
		}
		expected = slices.Clone(expected)
		slices.Sort(expected)
		slices.Sort(got)
		if !slices.Equal(got, expected) {
			return errors.New("назначения изменились, обновите PR")
		}
		return nil
	}
	if err := verify(before); err != nil {
		return err
	}
	requested := slices.Clone(before)
	for _, method := range []string{"POST", "DELETE"} {
		a, b := after, before
		if method == "DELETE" {
			a, b = b, a
		}
		var diff []string
		for _, k := range a {
			if !slices.Contains(b, k) {
				diff = append(diff, k)
			}
		}
		if len(diff) > 0 {
			// A successful POST may ignore an ineligible reviewer. Keep the
			// original reviewer until the new request is visible on GitHub.
			if method == "DELETE" && len(requested) > len(before) {
				if err := verify(requested); err != nil {
					return err
				}
			}
			if _, err := g.request(ctx, method, route, map[string][]string{"reviewers": diff}, nil); err != nil {
				return err
			}
			if method == "POST" {
				requested = append(requested, diff...)
			}
		}
	}
	return verify(after)
}

// Связь аккаунта и email берём из одного ответа GitHub. Имена не сравниваем.
func (g *GitHub) identities(ctx context.Context, meta *domain.PullCache) {
	var commits []struct {
		Author ghUser
		Commit struct{ Author struct{ Email string } }
	}
	if _, err := g.request(ctx, "GET", "/commits?per_page=100", nil, &commits); err != nil {
		return
	}
	for _, c := range commits {
		email, key := strings.ToLower(c.Commit.Author.Email), strings.ToLower(c.Author.Login)
		if email == "" || key == "" {
			continue
		}
		meta.Accounts[email] = key
		if c.Author.Type == "Bot" {
			meta.Blocked[key] = true
		}
	}
}

func githubSummary(m ghPR, p *domain.Pull, meta *domain.PullCache) *domain.Pull {
	if p == nil {
		p = &domain.Pull{}
	}
	var reviewers []string
	for _, u := range m.Reviewers {
		if u.Type != "Bot" {
			reviewers = append(reviewers, strings.ToLower(u.Login))
		}
	}
	slices.Sort(reviewers)
	var teams []string
	for _, team := range m.Teams {
		if team.Slug != "" {
			teams = append(teams, team.Slug)
		}
	}
	slices.Sort(teams)
	filesChanged := m.Head.SHA != p.HeadSHA || m.Base.Ref != p.Target || m.Head.SHA == "" && !m.Updated.Equal(p.Updated)
	if filesChanged {
		p.FilesOK = false
	}
	if filesChanged || !slices.Equal(teams, p.RemoteTeams) || !slices.Equal(reviewers, p.Remote) || m.Draft != p.Draft || !m.Updated.Equal(p.Updated) || (p.State == "opened") != (m.State == "open") {
		p.EventsOK = false
		p.MissingCommits = true
	}
	p.BaseSHA = m.Base.SHA
	p.Remote = reviewers
	p.RemoteTeams = teams
	state := "opened"
	if m.Merged != nil {
		state = "merged"
	} else if m.State == "closed" {
		state = "closed"
	}
	p.MergeRequest = domain.MergeRequest{IID: m.Number, Title: m.Title, State: state, AuthorLogin: strings.ToLower(m.User.Login), AuthorName: m.User.Login, CreatedAt: m.Created.UTC(), MergedAt: utc(m.Merged), ClosedAt: utc(m.Closed), Additions: -1, Deletions: -1, ProviderBot: m.User.Type == "Bot", ProviderAuthorID: m.User.ID}
	p.Fetched = time.Now().UTC()
	p.HeadSHA = m.Head.SHA
	p.Source, p.Target, p.URL, p.Draft, p.Updated, p.Body = m.Head.Ref, m.Base.Ref, m.HTML, m.Draft, m.Updated.UTC(), m.Body
	if m.User.Type == "Bot" {
		meta.Blocked[p.AuthorLogin] = true
	}
	return p
}

// RefreshOne сначала получает согласованный снимок. При любой ошибке
// оставляет ранее сохранённые данные в SQLite без изменений.
func (g *GitHub) RefreshOne(ctx context.Context, iid int, meta *domain.PullCache) (*domain.Pull, error) {
	var m ghPR
	if _, err := g.request(ctx, "GET", fmt.Sprintf("/pulls/%d", iid), nil, &m); err != nil {
		return nil, err
	}
	if m.Number != iid || m.Created.IsZero() {
		return nil, errors.New("некорректный ответ GitHub")
	}
	if meta.Blocked == nil {
		meta.Blocked = map[string]bool{}
	}
	meta.GitHub = true
	p := githubSummary(m, nil, meta)
	if err := g.details(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// Collaborators includes outside collaborators with read access.
func (g *GitHub) Collaborators(ctx context.Context, m *domain.PullCache) error {
	access := map[string]int64{}
	err := ghPages(ctx, g, "/collaborators", func(u ghUser) bool {
		if u.Type == "User" && human(u.Login, "") {
			access[strings.ToLower(u.Login)] = u.ID
		}
		return true
	})
	if err == nil {
		m.Access = access
		m.AccessAt = time.Now().UTC()
	}
	return err
}

var githubLogin = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}$`)

func (g *GitHub) Account(ctx context.Context, login string) (int64, error) {
	if !githubLogin.MatchString(login) {
		return 0, errors.New("некорректный GitHub login")
	}
	api := *g
	api.base = "https://api.github.com"
	var u ghUser
	_, err := api.request(ctx, "GET", "/users/"+login, nil, &u)
	g.exhausted, g.retryAt = api.exhausted, api.retryAt
	if err != nil {
		return 0, err
	}
	if u.Type != "User" || !strings.EqualFold(u.Login, login) || u.ID <= 0 {
		return 0, errors.New("не найден личный аккаунт GitHub")
	}
	return u.ID, nil
}
func (g *GitHub) CheckReviewer(ctx context.Context, login string, id int64) error {
	var result struct {
		Permission string
		User       ghUser
	}
	_, err := g.request(ctx, "GET", "/collaborators/"+url.PathEscape(login)+"/permission", nil, &result)
	if err != nil {
		return err
	}
	if !strings.EqualFold(result.User.Login, login) || result.User.ID != id || id <= 0 || result.Permission == "" || result.Permission == "none" || result.User.Type != "User" {
		return errors.New("не подтверждены права на репозиторий")
	}
	return nil
}

// FetchGitHubIssues reads issue status for process analytics only.
// It deliberately excludes pull requests returned by the issues endpoint and
// makes no claim that closing an issue constitutes accepted work.
func (g *GitHub) FetchGitHubIssues(ctx context.Context, since time.Time) ([]domain.Issue, error) {
	endpoint := "/issues?state=all&sort=updated&direction=desc"
	if !since.IsZero() {
		endpoint += "&since=" + since.UTC().Format(time.RFC3339)
	}
	var out []domain.Issue
	err := ghPages(ctx, g, endpoint, func(i struct {
		Number       int
		Title, State string
		PullRequest  *struct{} `json:"pull_request"`
		Labels       []struct{ Name string }
		User         ghUser
		Assignee     *ghUser
		Assignees    []ghUser
		CreatedAt    time.Time  `json:"created_at"`
		ClosedAt     *time.Time `json:"closed_at"`
	}) bool {
		if i.PullRequest != nil {
			return true
		}
		x := domain.Issue{IID: i.Number, Title: i.Title, State: i.State, AuthorLogin: i.User.Login, CreatedAt: i.CreatedAt.UTC(), ClosedAt: utc(i.ClosedAt)}
		if x.State == "open" {
			x.State = "opened"
		}
		for _, l := range i.Labels {
			x.Labels = append(x.Labels, l.Name)
		}
		if i.Assignee != nil {
			x.AssigneeLogin = i.Assignee.Login
			x.AssigneeName = i.Assignee.Login
			x.AssigneeBot = i.Assignee.Type == "Bot"
		} else if len(i.Assignees) > 0 {
			x.AssigneeLogin = i.Assignees[0].Login
			x.AssigneeName = i.Assignees[0].Login
			x.AssigneeBot = i.Assignees[0].Type == "Bot"
		}
		out = append(out, x)
		return true
	})
	return out, err
}
