package app

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/provider"
)

func reviewOwner(t *testing.T, a *App, p domain.Project, q FlowRequest) *flowBoard {
	t.Helper()
	b, err := a.ReviewFlow(t.Context(), p, "owner", true, q)
	if err != nil {
		t.Fatalf("%s: %v", q.Action, err)
	}
	return b
}

func TestAutoAssignQueue(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	a, p := reviewFixture(t, 30)
	ctx := t.Context()
	pulls, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Первые 25 PR без данных. Старший подходящий PR имеет больший номер.
	for _, r := range pulls[:25] {
		r.History = nil
	}
	pulls[29].CreatedAt = pulls[25].CreatedAt.Add(-time.Minute)
	pulls[28].Remote = []string{"a"}
	if err := a.Store.SavePulls(ctx, p.ID, pulls, meta); err != nil {
		t.Fatal(err)
	}
	call := func(q FlowRequest) *flowBoard { return reviewOwner(t, a, p, q) }
	for _, k := range []string{"a", "b"} {
		call(FlowRequest{Action: "member", Member: Profile{Login: k, Name: k, MaxReviews: 2, MaxLoad: 1}})
	}
	if err := a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	if b := call(FlowRequest{}); b.AutoAssign || b.Counts["active"] != 1 {
		t.Fatal("unexpected default", b.Counts)
	}
	enable := FlowRequest{Action: "auto_assign", Enabled: new(true), Search: "ignored", Tab: "done"}
	call(enable)
	call(enable)
	if err := a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	b := call(FlowRequest{Tab: "active"})
	if !b.AutoAssign || b.Counts["active"] != 4 || b.People["a"].Active != 2 || b.People["b"].Active != 2 {
		t.Fatal("existing load or limits ignored", b.Counts)
	}
	_, audit, _, _, err := a.Store.Pulls(ctx, p.ID)
	if err != nil || len(audit) != 3 {
		t.Fatal("duplicate or missing assignment", audit, err)
	}
	for i, want := range []struct {
		iid   int
		login string
	}{{30, "b"}, {26, "a"}, {27, "b"}} {
		if e := audit[i]; e.IID != want.iid || !slices.Equal(e.After, []string{want.login}) || e.Actor != "TeamPulse" || e.Mode != "local" {
			t.Fatal("wrong order or recipient", audit)
		}
	}
	// Освободился слот. Не возвращаем отменённую проверку, берём следующий PR.
	x := call(FlowRequest{Tab: "active", IID: 30}).Rows[0].Cycles[0]
	call(FlowRequest{Action: "cancel", IID: 30, Cycle: x.ID, Login: "b"})
	if err := a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	if b := call(FlowRequest{Tab: "active", IID: 28}); len(b.Rows) != 1 || b.Rows[0].Cycles[0].Login != "b" {
		t.Fatal("freed slot not reused")
	}
	call(FlowRequest{Action: "auto_assign", Enabled: new(false)})
	call(FlowRequest{Action: "member", Member: Profile{Login: "b", Name: "b", MaxReviews: 4}})
	if err := a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	if b := call(FlowRequest{}); b.AutoAssign || b.Counts["active"] != 4 {
		t.Fatal("disabling changed assignments")
	}
}

func TestAutoAssignGitHub(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	a, local := reviewFixture(t, 5)
	ctx := t.Context()
	pulls, _, _, meta, err := a.Store.Pulls(ctx, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := a.Box.Encrypt("mock")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Project{Name: "remote", RepoURL: "https://github.com/example/review", TokenEnc: enc}
	if err := a.Store.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	gh := &assignmentGitHub{pr: *pulls[1]}
	a.NewGitHub = func(repo, token string) provider.GitHubReviews {
		if repo != p.RepoURL || token != "mock" {
			t.Fatal("unexpected provider")
		}
		return gh
	}
	meta.Authenticated, meta.GitHub = true, true
	if err := a.Store.SavePulls(ctx, p.ID, pulls, meta); err != nil {
		t.Fatal(err)
	}
	// Выбор в графе тоже защищён, хотя локальный план не запускает таймер GitHub.
	if err := a.Store.RecordAssignment(ctx, p.ID, domain.Assignment{Mode: "local", IID: 1, After: []string{"b"}}); err != nil {
		t.Fatal(err)
	}
	call := func(q FlowRequest) *flowBoard { return reviewOwner(t, a, p, q) }
	call(FlowRequest{Action: "member", Member: Profile{Login: "a", Name: "Alice"}})
	call(FlowRequest{Action: "auto_assign", Enabled: new(true)})
	if reviewOwner(t, a, local, FlowRequest{}).AutoAssign || gh.writes != 0 {
		t.Fatal("toggle leaked between projects or published before the worker")
	}
	// GitHub уже получил назначение от другого пользователя.
	gh.pr.Remote = []string{"b"}
	if err := a.reviewTick(ctx, p); !errors.Is(err, domain.ErrInvalid) || gh.writes != 0 {
		t.Fatal("stale snapshot accepted", err)
	}
	gh.pr = *pulls[2]
	gh.pr.Changes = slices.Clone(gh.pr.Changes)
	gh.pr.Changes[0].Path = "unrelated.sql"
	if err := a.reviewTick(ctx, p); !errors.Is(err, domain.ErrInvalid) || gh.writes != 0 {
		t.Fatal("file list changed after ranking", err)
	}
	// При обрыве после публикации запрос не повторяется до сверки.
	gh.pr, gh.partial = *pulls[3], true
	if err := a.reviewTick(ctx, p); !errors.Is(err, domain.ErrInvalid) || gh.writes != 1 {
		t.Fatal("partial assignment", err, gh.writes)
	}
	if err := a.syncReviewProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	gh.pr, gh.partial = *pulls[4], false
	if err := a.reviewTick(ctx, p); err != nil || gh.writes != 2 {
		t.Fatal("next PR was blocked", err, gh.writes)
	}
	for range 2 {
		if err := a.reviewTick(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	b := call(FlowRequest{Tab: "active"})
	if gh.writes != 2 || b.Counts["active"] != 2 || b.People["a"].Active != 2 {
		t.Fatal("duplicate or missing provider assignment", gh.writes, b.Counts)
	}
	call(FlowRequest{Action: "auto_assign", Enabled: new(false)})
	next := *pulls[4]
	next.IID = 6
	gh.pr = next
	if err := a.Store.SavePulls(ctx, p.ID, []*domain.Pull{&next}, meta); err != nil {
		t.Fatal(err)
	}
	if err := a.reviewTick(ctx, p); err != nil || gh.writes != 2 || call(FlowRequest{}).AutoAssign {
		t.Fatal("disabled worker published", err)
	}
}

func TestAutoAssignAfterSync(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	a, p := reviewFixture(t, 1)
	ctx := t.Context()
	// Доступ к репозиторию сам по себе не делает человека членом команды.
	reviewOwner(t, a, p, FlowRequest{Action: "auto_assign", Enabled: new(true)})
	if err := a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	if b := reviewOwner(t, a, p, FlowRequest{}); b.Counts["active"] != 0 {
		t.Fatal("assigned to external collaborator")
	}
	reviewOwner(t, a, p, FlowRequest{Action: "member", Member: Profile{Login: "b", Name: "B"}})
	if err := a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	pulls, audit, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil || len(audit) != 1 {
		t.Fatal(audit, err)
	}
	// Новый экземпляр приложения читает настройку из SQLite.
	a = New(a.Cfg, a.Store, a.Box, a.Policy, a.Log)
	pulls[0].IID = 2
	for range 2 {
		if err := a.Store.SavePulls(ctx, p.ID, pulls, meta); err != nil {
			t.Fatal(err)
		}
		if err := a.reviewTick(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	_, audit, _, _, err = a.Store.Pulls(ctx, p.ID)
	if err != nil || len(audit) != 2 || audit[1].IID != 2 || !slices.Equal(audit[1].After, []string{"b"}) {
		t.Fatal("new PR after restart", audit, err)
	}
}

func TestAutoAssignEligibility(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	a, p := reviewFixture(t, 12)
	ctx := t.Context()
	pulls, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []Profile{
		{Login: "author"}, {Login: "a", Status: "vacation"}, {Login: "b", Disabled: true},
		{Login: "dependabot"}, {Login: "blocked"}, {Login: "outside", Team: "UI"},
		{Login: "busy", MaxLoad: .25}, {Login: "dev"}, {Login: "other"},
	} {
		d.Name = d.Login
		if d.Team == "" {
			d.Team = "API"
		}
		reviewOwner(t, a, p, FlowRequest{Action: "member", Member: d})
	}
	now := time.Now().UTC()
	meta.Blocked = map[string]bool{"blocked": true}
	meta.Access["collaborator"] = 104
	for _, r := range pulls {
		for _, k := range []string{"blocked", "dependabot", "outside", "busy", "collaborator", "dev"} {
			r.History[k] = &domain.Experience{Files: 1, Last: now}
		}
		r.Stack = map[string]map[string]int{"other": {"Go": 150, "": 150}}
	}
	pulls[0].State = "closed"
	pulls[1].State = "merged"
	pulls[2].Draft = true
	pulls[3].FilesOK = false
	pulls[4].EventsOK = false
	pulls[5].MissingCommits = true
	pulls[6].RemoteTeams = []string{"api"}
	pulls[7].Events = []domain.ReviewEvent{{Kind: "approved", Actor: "other", At: now}}
	pulls[8].ExcludedAuthors = []string{"Dev"}
	delete(pulls[9].History, "dev")
	if err := a.Store.SavePulls(ctx, p.ID, pulls, meta); err != nil {
		t.Fatal(err)
	}
	reviewOwner(t, a, p, FlowRequest{Action: "hide", IID: 11})
	reviewOwner(t, a, p, FlowRequest{Action: "auto_assign", Enabled: new(true)})
	_, audit, _, _, err := a.Store.Pulls(ctx, p.ID)
	if err != nil || len(audit) != 1 || audit[0].IID != 12 || !slices.Equal(audit[0].After, []string{"dev"}) {
		t.Fatal("only the qualified, available member should receive #12", audit, err)
	}
}

func TestAutoAssignConcurrentManual(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	a, p := reviewFixture(t, 1)
	ctx := t.Context()
	reviewOwner(t, a, p, FlowRequest{Action: "member", Member: Profile{Login: "a", Name: "A"}})
	var wg sync.WaitGroup
	for range 5 {
		for _, q := range []FlowRequest{{Action: "auto_assign", Enabled: new(true)}, {Action: "assign", Login: "b", IID: 1}} {
			wg.Go(func() {
				_, err := a.ReviewFlow(ctx, p, "owner", true, q)
				if err != nil && !errors.Is(err, domain.ErrSyncActive) && !errors.Is(err, domain.ErrInvalid) {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	reviewOwner(t, a, p, FlowRequest{Action: "auto_assign", Enabled: new(true)})
	_, audit, _, _, err := a.Store.Pulls(ctx, p.ID)
	s := newFlow()
	_, readErr := a.Store.ReadFlow(ctx, p.ID, s, false)
	if err != nil || readErr != nil || len(audit) != 1 || len(s.Cycles) != 1 || len(s.Jobs) != 1 {
		t.Fatal("duplicate assignment, cycle or notification", audit, s.Cycles, s.Jobs, err, readErr)
	}
}
