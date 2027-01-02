package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func reviewFixture(t testing.TB, n int) (*App, domain.Project) {
	t.Helper()
	a := newApp(t, true)
	p := domain.Project{Name: "reviews", RepoURL: "local"}
	if e := a.Store.CreateProject(t.Context(), &p); e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	var prs []*domain.Pull
	for i := 1; i <= n; i++ {
		prs = append(prs, &domain.Pull{MergeRequest: domain.MergeRequest{IID: i, Title: fmt.Sprint("PR ", i), State: "opened", AuthorLogin: "author", CreatedAt: now.Add(-time.Hour)}, FilesOK: true, EventsOK: true, Fetched: now,
			Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "team/a.go", Additions: 12}}, {FileChange: domain.FileChange{Path: "package-lock.json", Additions: 7000}}},
			History: map[string]*domain.Experience{"a": {Files: 1, Last: now}, "b": {Files: 1, Last: now}, "author": {Files: 1, Last: now}}})
	}
	if e := a.Store.SavePulls(t.Context(), p.ID, prs, domain.PullCache{Access: map[string]int64{"author": 10, "a": 22, "b": 33}}); e != nil {
		t.Fatal(e)
	}
	return a, p
}
func TestFlowDistribution(t *testing.T) {
	a, p := reviewFixture(t, 50)
	call := func(q FlowRequest) *flowBoard {
		t.Helper()
		b, e := a.ReviewFlow(t.Context(), p, "owner", true, q)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	c := defaultPolicy()
	c.Count = 50
	c.Load = 100
	call(FlowRequest{Action: "policy", Policy: c})
	if _, e := a.ReviewFlow(t.Context(), p, "owner", true, FlowRequest{Action: "assign", IID: 1, Login: "author"}); e == nil {
		t.Fatal("self")
	}
	for i := 1; i <= 50; i++ {
		b := call(FlowRequest{})
		if len(b.Rows) != min(25, 51-i) || b.Rows[0].Size.Label != "XS" || len(b.Rows[0].Choices) != 2 {
			t.Fatal("pagination, size or eligibility", i)
		}
		r := b.Rows[0]
		if r.IID != i || r.Choices[0].Score > 100 || r.Choices[0].Skill < 0 {
			t.Fatal("order/score")
		}
		call(FlowRequest{Action: "assign", IID: i, Login: r.Choices[0].Login})
		if d := b.People["a"].Active - b.People["b"].Active; d > 1 || d < -1 {
			t.Fatal("unbalanced", d)
		}
	}
	b := call(FlowRequest{Tab: "active"})
	if b.People["a"].Active != 25 || b.People["b"].Active != 25 || b.Counts["active"] != 50 {
		t.Fatal("imbalance")
	}
}
func TestFlowConcurrencyAndLifecycle(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	a, p := reviewFixture(t, 3)
	ctx := t.Context()
	call := func(q FlowRequest) *flowBoard {
		t.Helper()
		b, e := a.ReviewFlow(ctx, p, "owner", true, q)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	c := defaultPolicy()
	c.Count = 1
	c.Load = .5
	call(FlowRequest{Action: "policy", Policy: c})
	var wg sync.WaitGroup
	results := make(chan error, 3)
	for i := 1; i <= 3; i++ {
		wg.Go(func() {
			_, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "assign", Login: "a", IID: i})
			results <- err
		})
	}
	wg.Wait()
	close(results)
	n := 0
	for err := range results {
		if err == nil {
			n++
		}
	}
	if n != 1 {
		t.Fatal("expected exactly one accepted assignment", n)
	}
	b := call(FlowRequest{})
	if len(b.Rows[0].Choices) != 1 || b.Rows[0].Choices[0].Login != "b" {
		t.Fatal("limit")
	}
	r := call(FlowRequest{Tab: "active"}).Rows[0]
	x := r.Cycles[0]
	if x.Delivery != "Telegram не подключён" {
		t.Fatal(x.Delivery)
	}
	if _, e := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "member", Keep: true, Member: Profile{Name: "Alex", Login: "a", Status: "fired"}}); e == nil {
		t.Fatal("fired with active review")
	}
	call(FlowRequest{Action: "assign", Login: "b", Cycle: x.ID, IID: r.IID})
	call(FlowRequest{Action: "member", Member: Profile{Name: "Alex", Login: "a", Status: "fired"}})
	b = call(FlowRequest{Tab: "active"})
	if b.People["a"].Active != 0 || b.People["b"].Active != 1 || b.Rows[0].Cycles[0].Result != "cancelled" {
		t.Fatal("reassignment")
	}
	s := newFlow()
	if _, e := a.Store.ReadFlow(ctx, p.ID, s, false); e != nil {
		t.Fatal(e)
	}
	if len(s.Jobs) != 3 || s.Jobs[0].valid(s.Cycles[0]) || !s.Jobs[2].valid(s.Cycles[1]) {
		t.Fatal("persisted jobs")
	}
}
func TestFlowExtension(t *testing.T) {
	s := newFlow()
	s.Policy.PerPR = 5
	s.Policy.Zone = "Asia/Yekaterinburg"
	now := time.Date(2026, 1, 31, 18, 0, 0, 0, time.UTC)
	r := &FlowRow{IID: 5, pr: &domain.Pull{}}
	x := s.begin(r, "a", now, false)
	for i := 0; i < 3; i++ {
		old := x.Due
		if s.extend(x, "a", now, old) != nil || x.Due.Sub(old) != 12*time.Hour || s.extend(x, "a", now, old) == nil {
			t.Fatal("double extension")
		}
	}
	if s.extend(x, "a", now, x.Due) == nil || s.extend(x, "b", now, x.Due) == nil {
		t.Fatal("quota")
	}
	if s.extend(x, "a", now.Add(time.Hour), x.Due) != nil || s.extend(x, "a", x.Due, x.Due) == nil {
		t.Fatal("month/expiry")
	}
	c := defaultPolicy()
	c.Work = true
	c.Holidays = "2026-02-02"
	fri := time.Date(2026, 1, 30, 17, 0, 0, 0, time.UTC)
	if got := c.deadline(fri, 3); got != time.Date(2026, 2, 3, 11, 0, 0, 0, time.UTC) {
		t.Fatal(got)
	}
}
func TestFlowGitHubCycles(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	s := newFlow()
	pr := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 1, State: "opened", AuthorLogin: "author"}, FilesOK: true, EventsOK: true, HeadSHA: "v1", Fetched: now}
	r := &FlowRow{IID: 1, pr: pr, assigned: []string{"a"}}
	s.reconcile(r, now)
	r.assigned = nil
	pr.Events = []domain.ReviewEvent{{Kind: "review", Actor: "a", ReviewID: 1, At: now.Add(time.Minute)}}
	s.reconcile(r, now)
	if r.Tab != "active" {
		t.Fatal("comment completed PR")
	}
	s.schedule(now.Add(22 * time.Hour))
	s.schedule(now.Add(22 * time.Hour))
	if len(s.Jobs) != 2 {
		t.Fatal("reminder duplicated")
	}
	pr.Events = append(pr.Events, domain.ReviewEvent{Kind: "changes", Actor: "a", ReviewID: 2, Commit: "v1", At: now.Add(23 * time.Hour)})
	for range 2 {
		s.reconcile(r, now)
	}
	if r.Tab != "done" || len(s.Cycles) != 1 || s.Jobs[1].valid(s.Cycles[0]) {
		t.Fatal("decision", r.Tab)
	}
	pr.HeadSHA = "v2"
	s.reconcile(r, now)
	if r.Tab != "queue" || r.Previous != "a" {
		t.Fatal("stale review")
	}
	pr.Events = append(pr.Events, domain.ReviewEvent{Kind: "assign", Target: "a", At: now.Add(25 * time.Hour)})
	r.assigned = []string{"a"}
	s.reconcile(r, now)
	s.reconcile(r, now)
	if len(r.Cycles) != 2 || r.Tab != "active" {
		t.Fatal("repeat")
	}
	pr.HeadSHA = "v3"
	due := r.Cycles[1].Due
	s.reconcile(r, now)
	if r.Cycles[1].Due != due {
		t.Fatal("reset deadline")
	}
	pr.State = "closed"
	s.reconcile(r, now)
	if r.Cycles[1].done() {
		t.Fatal("closed without review")
	}
	pr.Events = append(pr.Events, domain.ReviewEvent{Kind: "dismissed", ReviewID: 2, At: now.Add(28 * time.Hour)})
	s.reconcile(r, now)
	if r.Tab != "archive" {
		t.Fatal("dismissal")
	}
}
func TestReviewMembersCSVAndTelegram(t *testing.T) {
	a, p := reviewFixture(t, 1)
	q := FlowRequest{Action: "import", CSV: "name;github_username;telegram_username\nИван;IVAN;@ivan\nДругой;ivan;@duplicate\n"}
	for range 2 {
		b, e := a.ReviewFlow(t.Context(), p, "owner", true, q)
		if e != nil || b.Preview[1].Error != "Дубликат" {
			t.Fatal(e)
		}
	}
	s := newFlow()
	if _, e := a.Store.ReadFlow(t.Context(), p.ID, s, false); e != nil {
		t.Fatal(e)
	}
	d := s.Members["ivan"]
	if len(s.Members) != 1 || d.Chat != 0 || d.Name != "Иван" {
		t.Fatal("import")
	}
	now := time.Now().UTC()
	d.Status = "vacation"
	d.From = now.AddDate(0, 0, 1).Format(time.DateOnly)
	d.Until = d.From
	if !d.unavailable(now, now.AddDate(0, 0, 2), s.Policy) || d.unavailable(now.AddDate(0, 0, 2), now.AddDate(0, 0, 3), s.Policy) {
		t.Fatal("availability")
	}
	t.Setenv("TELEGRAM_BOT_USERNAME", "test")
	t.Setenv("TELEGRAM_BOT_TOKEN", "test")
	url, e := s.link(p.ID, "ivan", now)
	if e != nil {
		t.Fatal(e)
	}
	_, raw, _ := strings.Cut(url, "start=")
	if s.bind(raw, 8, 8, now.Add(time.Hour)) || !s.bind(raw, 7, 7, now) || s.bind(raw, 8, 8, now) {
		t.Fatal("binding")
	}
	d.Telegram = "@different"
	if d.Chat != 7 || d.TGUser != 7 {
		t.Fatal("identity")
	}
}
func TestReviewRoles(t *testing.T) {
	a, p := reviewFixture(t, 1)
	ctx := t.Context()
	for _, k := range []string{"a", "b"} {
		if _, e := a.Store.CreateUser(ctx, "user-"+k, "test"); e != nil {
			t.Fatal(e)
		}
		role := "developer"
		if k == "a" {
			role = "manager"
		}
		_, e := a.ReviewFlow(ctx, p, "admin", true, FlowRequest{Action: "member", Member: Profile{Login: k, Name: k, User: "user-" + k, Team: k, Role: role}})
		if e != nil {
			t.Fatal(e)
		}
	}
	for _, k := range []string{"a", "b"} {
		b, e := a.ReviewFlow(ctx, p, "user-"+k, false, FlowRequest{})
		if e != nil || len(b.People) != 1 || b.People[k] == nil {
			t.Fatal(e)
		}
		if _, e = a.ReviewFlow(ctx, p, "user-"+k, false, FlowRequest{Action: "assign", Login: "b", IID: 1}); e == nil {
			t.Fatal("cross-team or developer assignment")
		}
		if _, e = a.ReviewFlow(ctx, p, "user-"+k, false, FlowRequest{Action: "reset"}); e == nil {
			t.Fatal("settings")
		}
	}
}

func TestReviewLimitsAndAbsence(t *testing.T) {
	a, p := reviewFixture(t, 3)
	ctx := t.Context()
	call := func(q FlowRequest) *flowBoard {
		t.Helper()
		f, e := a.ReviewFlow(ctx, p, "owner", true, q)
		if e != nil {
			t.Fatal(e)
		}
		return f
	}
	call(FlowRequest{Action: "member", Member: Profile{Name: "A", Login: "a", Status: "vacation", Until: time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)}})
	if got := call(FlowRequest{}).Rows[0].Choices; len(got) != 1 || got[0].Login != "b" {
		t.Fatal(got)
	}
	call(FlowRequest{Action: "member", Member: Profile{Name: "B", Login: "b", MaxLoad: .5}})
	call(FlowRequest{Action: "assign", IID: 1, Login: "b"})
	if len(call(FlowRequest{}).Rows[0].Choices) != 0 {
		t.Fatal("overloaded recommendation")
	}
	if _, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "assign", IID: 2, Login: "b"}); err == nil {
		t.Fatal("missing override reason")
	}
	call(FlowRequest{Action: "assign", IID: 2, Login: "b", Reason: "emergency"})
	call(FlowRequest{Action: "member", Member: Profile{Name: "A", Login: "a", Status: "sick", Until: time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)}})
	if e := a.reviewTick(ctx, p); e != nil {
		t.Fatal(e)
	}
	if call(FlowRequest{}).People["a"].Status != "active" {
		t.Fatal("automatic return")
	}
}
func TestUnconfirmedGitHubRequest(t *testing.T) {
	a, p := reviewFixture(t, 1)
	p.RepoURL = "https://github.com/test/repo"
	if _, e := a.ReviewFlow(t.Context(), p, "owner", true, FlowRequest{Action: "assign", Login: "a", IID: 1}); e == nil {
		t.Fatal("no token")
	}
	f, e := a.ReviewFlow(t.Context(), p, "owner", true, FlowRequest{})
	if e != nil || f.Counts["active"] != 0 || f.People["a"].Load != 0 {
		t.Fatal("false success", e)
	}
}

type reviewTransport func(*http.Request) (*http.Response, error)

func (rt reviewTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func TestReviewBotDeliveryAndRestart(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "dummy")
	t.Setenv("TELEGRAM_BOT_USERNAME", "tester")
	a, p := reviewFixture(t, 1)
	ctx := t.Context()
	s := newFlow()
	v, err := a.Store.ReadFlow(ctx, p.ID, s, true)
	if err != nil {
		t.Fatal(err)
	}
	s.Members["a"] = &Member{Profile: Profile{Login: "a", Name: "Alex", Status: "active", Telegram: "@new"}, Chat: 123, TGUser: 123}
	if err = a.Store.SaveFlow(ctx, p.ID, v, s, nil); err != nil {
		t.Fatal(err)
	}
	a.Store.ReleaseFlow(p.ID, v)
	attempts := 0
	var callback string
	old := telegramClient.Transport
	t.Cleanup(func() { telegramClient.Transport = old })
	telegramClient.Transport = reviewTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/botdummy/sendMessage" {
			t.Fatal(req.URL.Path)
		}
		var body struct {
			Chat_ID      int64
			Text         string
			Reply_markup struct {
				Inline_keyboard [][]struct{ Callback_data string }
			}
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Chat_ID != 123 || !strings.Contains(body.Text, "#1") {
			t.Fatal("wrong message")
		}
		attempts++
		if attempts == 1 {
			return nil, fmt.Errorf("temporary")
		}
		if callback == "" {
			callback = body.Reply_markup.Inline_keyboard[0][0].Callback_data
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{}}`))}, nil
	})
	if _, err = a.ReviewFlow(ctx, p, "admin", true, FlowRequest{Action: "assign", IID: 1, Login: "a"}); err != nil {
		t.Fatal(err)
	}
	if err = a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	s = newFlow()
	v, err = a.Store.ReadFlow(ctx, p.ID, s, true)
	if err != nil {
		t.Fatal(err)
	}
	if s.Jobs[0].Done || s.Cycles[0].Delivery != "Ошибка отправки" {
		t.Fatal("no retry")
	}
	s.Jobs[0].Next = time.Now().UTC()
	if err = a.Store.SaveFlow(ctx, p.ID, v, s, nil); err != nil {
		t.Fatal(err)
	}
	a.Store.ReleaseFlow(p.ID, v)
	restarted := New(a.Cfg, a.Store, a.Box, a.Policy, a.Log)
	for range 2 {
		if err = restarted.reviewTick(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if attempts != 2 || callback == "" {
		t.Fatal("lost or duplicated job", attempts)
	}
	m := tgMessage{From: tgPerson{ID: 123}, Chat: tgPerson{ID: 123, Type: "private"}}
	for range 2 {
		if _, err = restarted.botCommand(ctx, p, m, callback); err != nil {
			t.Fatal(err)
		}
	}
	s = newFlow()
	if _, err = a.Store.ReadFlow(ctx, p.ID, s, false); err != nil || len(s.Cycles[0].Extensions) != 1 {
		t.Fatal("callback", err)
	}
}

func TestHideReviewAndRestoreAfterSync(t *testing.T) {
	a, p := reviewFixture(t, 2)
	ctx := t.Context()
	call := func(q FlowRequest) *flowBoard {
		t.Helper()
		b, err := a.ReviewFlow(ctx, p, "owner", true, q)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	call(FlowRequest{Action: "assign", IID: 1, Login: "a"})
	x := call(FlowRequest{Tab: "active"}).Rows[0].Cycles[0]
	call(FlowRequest{Action: "hide", IID: 1})
	if _, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "remind", IID: 1, Cycle: x.ID}); err == nil {
		t.Fatal("hidden reminder")
	}
	b := call(FlowRequest{Tab: "hidden", View: "list"})
	if b.Total != 1 || b.Counts["active"] != 0 || b.Counts["queue"] != 1 || b.People["a"].Active != 0 || b.People["a"].Load != 0 || b.Rows[0].HiddenAt == nil {
		t.Fatal("hidden PR still counted")
	}
	b.state.schedule(x.Due.Add(time.Hour))
	if b.state.Cycles[0].Late || b.state.canExtend(b.state.Cycles[0], "a", time.Now()) {
		t.Fatal("hidden timer is active")
	}
	old, err := a.ReviewBoard(ctx, p.ID, time.Now())
	if err != nil || len(old.Rows) != 1 || old.Rows[0].IID != 2 {
		t.Fatal("legacy visibility", err)
	}
	prs, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	prs[0].Title = "synced"
	if err = a.Store.SavePulls(ctx, p.ID, prs, meta); err != nil {
		t.Fatal(err)
	}
	if err = a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	if b := call(FlowRequest{Tab: "hidden", Search: "synced"}); b.Total != 1 {
		t.Fatal("hidden PR returned on sync")
	}
	call(FlowRequest{Action: "restore", IID: 1})
	b = call(FlowRequest{Tab: "active", IID: 1})
	if b.Total != 1 || b.People["a"].Active != 1 || b.Rows[0].Cycles[0].ID != x.ID || b.Rows[0].Cycles[0].Due.Before(x.Due) {
		t.Fatal("lost assignment on restore")
	}
	if b.Counts["hidden"] != 0 || len(b.Rows[0].History) < 3 {
		t.Fatal("missing history")
	}
}

func TestPreviewWithoutCollaboratorList(t *testing.T) {
	a, p := reviewFixture(t, 2)
	ctx := t.Context()

	prs, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	meta.Access = nil
	prs[1].Remote = []string{"a"}
	if err = a.Store.SavePulls(ctx, p.ID, prs, meta); err != nil {
		t.Fatal(err)
	}
	for _, login := range []string{"a", "b"} {
		if _, err = a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "member", Member: Profile{Login: login, Name: login, MaxReviews: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	p.RepoURL = "https://github.com/example/repo"
	b, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{View: "list"})
	if err != nil || len(b.Rows) != 1 || len(b.Rows[0].Choices) != 1 {
		t.Fatal("preview missing or busy candidate offered", err)
	}
	c := b.Rows[0].Choices[0]
	if c.Login != "b" || !c.PreviewOnly || c.After > b.People["b"].Limit {
		t.Fatal(c)
	}
	if _, err = a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "assign", IID: 1, Login: "b"}); err == nil {
		t.Fatal("published without access")
	}
	meta.Access = map[string]int64{"a": 22}
	if err = a.Store.SavePulls(ctx, p.ID, prs, meta); err != nil {
		t.Fatal(err)
	}
	b, err = a.ReviewFlow(ctx, p, "owner", true, FlowRequest{View: "list"})
	if err != nil || len(b.Rows[0].Choices) != 0 {
		t.Fatal("candidate missing from confirmed collaborators", err)
	}
}
