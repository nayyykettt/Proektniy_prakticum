package provider

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/retry"
	"teampulse/internal/secure"
)

// T1Code — клиент REST API Т1 Код (Сфера.Код). Платформа совместима с GitLab API v4,
// поэтому клиент работает и с gitlab.com / self-hosted GitLab.
type T1Code struct {
	base    string // https://host/api/v4
	project string // URL-экранированный ID или путь group/project
	token   string
	http    *http.Client
	workers int           // параллельные запросы деталей MR
	backoff time.Duration // базовая пауза перед повтором
}

// NewT1Code создаёт клиент. baseURL — адрес инстанса (https://code.example.ru).
func NewT1Code(baseURL, projectID, token string, client *http.Client) (*T1Code, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	baseURL = strings.TrimSuffix(baseURL, "/api/v4")
	if baseURL == "" || strings.TrimSpace(projectID) == "" {
		return nil, fmt.Errorf("%w: для Т1 Код нужны адрес инстанса и ID проекта", domain.ErrInvalid)
	}
	u, err := secure.ValidateRemoteURL(context.Background(), baseURL, true)
	if err != nil {
		return nil, fmt.Errorf("%w: адрес Т1 Код: %v", domain.ErrInvalid, err)
	}
	if token != "" {
		if err := secure.ValidateTokenURL(u); err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrInvalid, err)
		}
	}
	if client == nil {
		client = secure.NewRemoteClient(false, 30*time.Second)
	}
	// PRIVATE-TOKEN нужно защищать и при передаче стороннего HTTP-клиента.
	protected := *client
	protected.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := secure.SameOriginRedirect(req, via); err != nil {
			return err
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		return nil
	}
	return &T1Code{
		base:    baseURL + "/api/v4",
		project: url.PathEscape(strings.Trim(projectID, "/")),
		token:   token,
		http:    &protected,
		workers: 4,
		backoff: time.Second,
	}, nil
}

// APIError — ошибка ответа API с понятным описанием.
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return fmt.Sprintf("Т1 Код: %s (HTTP %d)", e.Msg, e.Status) }

type apiUser struct {
	ID       int64
	State    string
	Bot      bool
	Username string `json:"username"`
	Name     string `json:"name"`
}

type apiMR struct {
	SHA                                                string
	Diff_refs                                          struct{ Head_sha string }
	Source_branch, Target_branch, Web_url, Description string
	Draft                                              bool
	Updated_at                                         time.Time
	Reviewers                                          []apiUser
	IID                                                int        `json:"iid"`
	Title                                              string     `json:"title"`
	State                                              string     `json:"state"`
	CreatedAt                                          time.Time  `json:"created_at"`
	MergedAt                                           *time.Time `json:"merged_at"`
	ClosedAt                                           *time.Time `json:"closed_at"`
	Author                                             apiUser    `json:"author"`
}

type apiNote struct {
	ID        int64
	Commit_id string
	Position  struct{ Old_path, New_path, Head_sha string }
	Type      string
	Body      string    `json:"body"`
	System    bool      `json:"system"`
	CreatedAt time.Time `json:"created_at"`
	Author    apiUser   `json:"author"`
}

type apiIssue struct {
	IID       int        `json:"iid"`
	Title     string     `json:"title"`
	Labels    []string   `json:"labels"`
	State     string     `json:"state"`
	CreatedAt time.Time  `json:"created_at"`
	ClosedAt  *time.Time `json:"closed_at"`
	Author    apiUser    `json:"author"`
	Assignees []apiUser  `json:"assignees"`
	Assignee  *apiUser   `json:"assignee"`
}

// FetchMergeRequests загружает MR и для каждого — ревью (комментарии, approve) и размер diff.
func (c *T1Code) FetchMergeRequests(ctx context.Context, since time.Time) ([]domain.MergeRequest, error) {
	q := url.Values{"state": {"all"}, "scope": {"all"}, "order_by": {"updated_at"}, "sort": {"desc"}}
	if !since.IsZero() {
		q.Set("updated_after", since.UTC().Format(time.RFC3339))
	}
	var raw []apiMR
	if err := c.paginate(ctx, "/projects/"+c.project+"/merge_requests", q, func(dec *json.Decoder) error {
		var page []apiMR
		if err := dec.Decode(&page); err != nil {
			return err
		}
		raw = append(raw, page...)
		return nil
	}); err != nil {
		return nil, err
	}

	out := make([]domain.MergeRequest, len(raw))
	for i, m := range raw {
		state := m.State
		if state == "locked" {
			state = "opened"
		}
		out[i] = domain.MergeRequest{
			IID: m.IID, Title: m.Title, State: state, CreatedAt: m.CreatedAt.UTC(),
			MergedAt: utc(m.MergedAt), ClosedAt: utc(m.ClosedAt),
			AuthorLogin: m.Author.Username, AuthorName: m.Author.Name,
			Additions: -1, Deletions: -1, ProviderBot: m.Author.Bot, ProviderAuthorID: m.Author.ID,
		}
		pull := &domain.Pull{Source: m.Source_branch, Target: m.Target_branch, URL: m.Web_url, Body: m.Description, Draft: m.Draft, Updated: m.Updated_at.UTC(), EventsOK: true}
		for _, u := range m.Reviewers {
			if !u.Bot && u.Username != "" {
				pull.Remote = append(pull.Remote, strings.ToLower(u.Username))
			}
		}
		pull.HeadSHA = exactRevision(m.SHA, m.Diff_refs.Head_sha)
		out[i].HeadRevision = pull.HeadSHA
		out[i].Details = pull
		if state == "merged" && out[i].MergedAt == nil { // старые версии API
			out[i].MergedAt = utc(m.ClosedAt)
		}
	}

	// Детали — параллельно ограниченным пулом, чтобы не упираться в rate limit.
	// The batch is all-or-nothing. Stop dispatching work as soon as one
	// definitive error makes it unsavable; a long Retry-After must also stop
	// other queued reads. Preserve the original provider error for the caller.
	batch, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var wg sync.WaitGroup
	slots := make(chan struct{}, c.workers)
dispatch:
	for i := range out {
		select {
		case slots <- struct{}{}:
		case <-batch.Done():
			break dispatch
		}
		if batch.Err() != nil {
			<-slots
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := c.fillDetails(batch, &out[i]); err != nil {
				stop(err)
			}
		})
	}
	wg.Wait()
	if err := context.Cause(batch); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *T1Code) fillDetails(ctx context.Context, mr *domain.MergeRequest) error {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", c.project, mr.IID)
	revision := "t1:initial"
	var evidenceKnown = true
	err := c.paginate(ctx, path+"/notes", url.Values{"sort": {"asc"}, "order_by": {"created_at"}}, func(dec *json.Decoder) error {
		var notes []apiNote
		if err := dec.Decode(&notes); err != nil {
			return err
		}
		for _, n := range notes {
			body := strings.ToLower(strings.TrimSpace(n.Body))
			if n.CreatedAt.IsZero() {
				continue
			}
			event := domain.ReviewEvent{Actor: strings.ToLower(n.Author.Username), ActorID: n.Author.ID, At: n.CreatedAt.UTC(), ReviewID: n.ID}
			if n.ID > 0 {
				event.EventKey = fmt.Sprintf("t1:note:%d", n.ID)
			}
			independent := human(n.Author.Username, mr.AuthorLogin) && !n.Author.Bot && (mr.ProviderAuthorID == 0 || n.Author.ID != mr.ProviderAuthorID)
			if n.System {
				switch {
				case body == "marked this merge request as ready" || body == "marked this merge request as ready for review":
					event.Kind = "ready"
				case body == "requested changes" && independent:
					event.Kind = "changes"
				case body == "approved this merge request" && independent:
					event.Kind = "approved"
				case body == "unapproved this merge request" && independent:
					event.Kind = "dismissed"
				case strings.HasPrefix(body, "requested review from @") && !strings.Contains(strings.TrimPrefix(body, "requested review from @"), " "):
					event.Kind = "assign"
					event.Target = strings.TrimPrefix(body, "requested review from @")
				case strings.HasPrefix(body, "added ") && strings.Contains(body, " commit"), strings.Contains(body, "force-pushed"):
					event.Kind = "revision"
					revision = ""
					if event.EventKey != "" {
						revision = event.EventKey
					}
				}
			} else {
				if !independent {
					continue
				}
				mr.Comments++
				if n.Type == "DiffNote" {
					event.Kind = "review" // graph/response time, not an approval
					if n.Position.New_path != "" {
						event.Path = n.Position.New_path
					}
					if event.Path == "" {
						event.Path = n.Position.Old_path
					}
				} else {
					continue // general discussion is not review evidence
				}
			}
			if event.Kind == "" {
				continue
			}
			if event.Kind == "approved" || event.Kind == "changes" || event.Kind == "dismissed" {
				event.Commit = exactRevision(n.Commit_id, n.Position.Head_sha)
				// A timeline marker identifies an episode but not the exact
				// commit reviewed. Never use it as a final-version proof.
				if event.Commit == "" {
					event.Commit = revision
				}
				if event.EventKey == "" {
					evidenceKnown = false
				}
				if event.EventKey != "" {
					mr.Reviews = append(mr.Reviews, domain.Review{EventKey: event.EventKey, Kind: event.Kind, Revision: event.Commit, At: event.At, AuthorLogin: event.Actor, AuthorName: n.Author.Name, ProviderActorID: event.ActorID})
					if event.Kind != "dismissed" && (mr.FirstReviewAt == nil || event.At.Before(*mr.FirstReviewAt)) {
						at := event.At
						mr.FirstReviewAt = &at
					}
				}
			}
			mr.Details.Events = append(mr.Details.Events, event)
		}
		return nil
	})
	if err != nil {
		return err
	}
	mr.ReviewsComplete = evidenceKnown
	// HeadRevision comes from the provider's structured SHA, not a note.
	add, del, err := c.diffSize(ctx, path, mr.Details)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusForbidden) {
			return nil // размер неизвестен — не критично
		}
		return err
	}
	if len(mr.Details.Changes) > 0 {
		err = c.paginate(ctx, path+"/commits", nil, func(dec *json.Decoder) error {
			var commits []struct{ ID string }
			if err := dec.Decode(&commits); err != nil {
				return err
			}
			for _, item := range commits {
				mr.Details.CommitsSHA = append(mr.Details.CommitsSHA, item.ID)
			}
			return nil
		})
		if err != nil {
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != 403 && apiErr.Status != 404 {
				return err
			}
			mr.Details.MissingCommits = true
		}
	}
	mr.Details.FilesOK = true
	mr.Additions, mr.Deletions = add, del
	return nil
}

// diffSize считает строки +/- по unified diff MR.
func (c *T1Code) diffSize(ctx context.Context, mrPath string, p *domain.Pull) (int, int, error) {
	var add, del int
	err := c.paginate(ctx, mrPath+"/diffs", nil, func(dec *json.Decoder) error {
		var diffs []struct {
			Diff                                                                       string `json:"diff"`
			Old_path, New_path                                                         string
			New_file, Deleted_file, Renamed_file, Generated_file, Too_large, Collapsed bool
		}
		if err := dec.Decode(&diffs); err != nil {
			return err
		}
		for _, d := range diffs {
			a, r := countDiff(d.Diff)
			kind := "modified"
			switch {
			case d.New_file:
				kind = "added"
			case d.Deleted_file:
				kind = "removed"
			case d.Renamed_file:
				kind = "renamed"
			}
			f := domain.FileChange{Path: d.New_path, Kind: kind, Additions: a, Deletions: r, Excluded: d.Generated_file}
			if d.Renamed_file {
				f.PreviousPath = d.Old_path
			}
			if d.Collapsed || d.Too_large {
				f.Additions = -1
				f.Deletions = -1
			}
			if f.Path != "" {
				p.Changes = append(p.Changes, domain.PullFile{FileChange: f})
			}
			add += a
			del += r
		}
		return nil
	})
	return add, del, err
}

func countDiff(diff string) (add, del int) {
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+"):
			add++
		case strings.HasPrefix(line, "-"):
			del++
		}
	}
	return add, del
}

// FetchIssues загружает задачи проекта.
func (c *T1Code) FetchIssues(ctx context.Context, since time.Time) ([]domain.Issue, error) {
	q := url.Values{"state": {"all"}, "scope": {"all"}, "order_by": {"updated_at"}}
	if !since.IsZero() {
		q.Set("updated_after", since.UTC().Format(time.RFC3339))
	}
	var out []domain.Issue
	err := c.paginate(ctx, "/projects/"+c.project+"/issues", q, func(dec *json.Decoder) error {
		var page []apiIssue
		if err := dec.Decode(&page); err != nil {
			return err
		}
		for _, is := range page {
			d := domain.Issue{IID: is.IID, Title: is.Title, Labels: is.Labels, State: is.State,
				AuthorLogin: is.Author.Username, CreatedAt: is.CreatedAt.UTC(), ClosedAt: utc(is.ClosedAt)}
			assignee := is.Assignee
			if len(is.Assignees) > 0 {
				assignee = &is.Assignees[0]
			}
			if assignee != nil {
				d.AssigneeLogin, d.AssigneeName, d.AssigneeBot = assignee.Username, assignee.Name, assignee.Bot
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

// AssignIssue назначает задачу пользователю (Zerocracy: автоматическое распределение).
func (c *T1Code) AssignIssue(ctx context.Context, iid int, login string) error {
	var users []struct {
		ID int64 `json:"id"`
	}
	resp, err := c.do(ctx, http.MethodGet, "/users", url.Values{"username": {login}}, nil)
	if err != nil {
		return err
	}
	err = json.NewDecoder(resp.Body).Decode(&users)
	resp.Body.Close()
	if err != nil {
		return err
	}
	if len(users) == 0 {
		return fmt.Errorf("%w: пользователь %q не найден в Т1 Код", domain.ErrNotFound, login)
	}
	body := strings.NewReader(fmt.Sprintf(`{"assignee_ids":[%d]}`, users[0].ID))
	resp, err = c.do(ctx, http.MethodPut, fmt.Sprintf("/projects/%s/issues/%d", c.project, iid), nil, body)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// paginate обходит страницы по заголовку X-Next-Page.
func (c *T1Code) paginate(ctx context.Context, path string, q url.Values, fn func(*json.Decoder) error) error {
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", "100")
	page := 1
	for i := 0; i < 1000; i++ {
		q.Set("page", strconv.Itoa(page))
		resp, err := c.do(ctx, http.MethodGet, path, q, nil)
		if err != nil {
			return err
		}
		err = fn(json.NewDecoder(resp.Body))
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("Т1 Код: неожиданный формат ответа %s: %w", path, err)
		}
		next := resp.Header.Get("X-Next-Page")
		if next == "" {
			return nil
		}
		n, err := strconv.Atoi(next)
		if err != nil || n <= page {
			return errors.New("Т1 Код: некорректный номер следующей страницы")
		}
		page = n
	}
	return errors.New("Т1 Код: превышен лимит страниц; неполная загрузка не сохранена")
}

// do выполняет запрос с повторами при 429/5xx и сетевых сбоях.
func (c *T1Code) do(ctx context.Context, method, path string, q url.Values, body io.ReadSeeker) (*http.Response, error) {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	const attempts = 4
	var lastErr error
	for attempt := range attempts {
		if attempt > 0 {
			wait := retry.Delay(c.backoff<<(attempt-1), "")
			if ra, ok := lastErr.(*retryAfter); ok && ra.d > 0 {
				wait = ra.d
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
			if body != nil {
				_, _ = body.Seek(0, io.SeekStart)
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, u, body)
		if err != nil {
			return nil, err
		}
		if c.token != "" { // публичные проекты читаются и без токена
			req.Header.Set("PRIVATE-TOKEN", c.token)
		}
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if method != http.MethodGet {
				return nil, errors.New("Т1 Код не подтвердил операцию")
			}
			lastErr = errors.New("Т1 Код недоступен")
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			delay := retry.Delay(c.backoff<<attempt, resp.Header.Get("Retry-After"))
			resp.Body.Close()
			if method != http.MethodGet || delay > 30*time.Second {
				return nil, &APIError{Status: resp.StatusCode, Msg: "сервис перегружен или недоступен, проверьте результат позже"}
			}
			lastErr = &retryAfter{d: delay, status: resp.StatusCode}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			return nil, &APIError{Status: resp.StatusCode, Msg: statusText(resp.StatusCode)}
		}
		resp.Body = http.MaxBytesReader(nil, resp.Body, 16<<20)
		return resp, nil
	}
	if ra, ok := lastErr.(*retryAfter); ok {
		return nil, &APIError{Status: ra.status, Msg: "сервис перегружен или недоступен, повторите позже"}
	}
	return nil, lastErr
}

type retryAfter struct {
	d      time.Duration
	status int
}

func (r *retryAfter) Error() string { return "retry" }

func statusText(code int) string {
	switch code {
	case http.StatusUnauthorized:
		return "нужен действующий токен доступа (read_api): токен не задан, неверен или просрочен"
	case http.StatusForbidden:
		return "у токена недостаточно прав (нужен scope read_api)"
	case http.StatusNotFound:
		return "проект не найден — проверьте ID/путь проекта"
	}
	return "ошибка запроса"
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (c *T1Code) Assign(ctx context.Context, iid int, before, after []string) error {
	ids := []int64{}
	for _, login := range after {
		resp, err := c.do(ctx, "GET", "/users", url.Values{"username": {login}}, nil)
		if err != nil {
			return err
		}
		var users []apiUser
		err = json.NewDecoder(resp.Body).Decode(&users)
		resp.Body.Close()
		if err != nil || len(users) != 1 || users[0].ID <= 0 || users[0].Bot || users[0].State != "active" || !strings.EqualFold(users[0].Username, login) {
			return errors.New("нет активной учётной записи Т1 Код")
		}
		ids = append(ids, users[0].ID)
	}
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", c.project, iid)
	check := func(method string, body io.ReadSeeker, expected []string) error {
		resp, err := c.do(ctx, method, path, nil, body)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var m apiMR
		if err = json.NewDecoder(resp.Body).Decode(&m); err != nil {
			return err
		}
		var got []string
		for _, u := range m.Reviewers {
			got = append(got, strings.ToLower(u.Username))
		}
		expected = slices.Clone(expected)
		slices.Sort(got)
		slices.Sort(expected)
		if m.IID != iid || m.Reviewers == nil || !slices.Equal(expected, got) {
			return errors.New("Т1 Код не подтвердил состав ревьюеров, обновите PR")
		}
		return nil
	}
	if err := check("GET", nil, before); err != nil {
		return err
	}
	b, _ := json.Marshal(map[string][]int64{"reviewer_ids": ids})
	return check("PUT", strings.NewReader(string(b)), after)
}

// ReviewMembers использует только опубликованные адреса и явный статус участника.
func (c *T1Code) ReviewMembers(ctx context.Context, meta *domain.PullCache) error {
	accounts, blocked := map[string]string{}, map[string]bool{}
	err := c.paginate(ctx, "/projects/"+c.project+"/members/all", nil, func(dec *json.Decoder) error {
		var users []struct {
			Username, State, Public_email string
			Bot                           bool
			Access_level                  *int
		}
		if err := dec.Decode(&users); err != nil {
			return err
		}
		for _, u := range users {
			k := strings.ToLower(u.Username)
			if u.Public_email != "" && k != "" {
				accounts[strings.ToLower(u.Public_email)] = k
			}
			if u.Bot || u.State != "" && u.State != "active" || u.Access_level != nil && *u.Access_level < 20 {
				blocked[k] = true
			}
		}
		return nil
	})
	if err == nil {
		meta.Accounts, meta.Blocked = accounts, blocked
	}
	return err
}

func exactRevision(values ...string) string {
	var out string
	for _, v := range values {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" {
			continue
		}
		if len(v) != 40 && len(v) != 64 {
			return ""
		}
		if _, err := hex.DecodeString(v); err != nil {
			return ""
		}
		if out != "" && out != v {
			return ""
		}
		out = v
	}
	return out
}
