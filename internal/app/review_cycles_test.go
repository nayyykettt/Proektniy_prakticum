package app

import (
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestResyncSameReviewer(t *testing.T) {
	start := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	p := &domain.Pull{HeadSHA: "v1", Fetched: start, MergeRequest: domain.MergeRequest{State: "opened", IID: 11, CreatedAt: start.Add(-time.Hour)}}
	r := &FlowRow{IID: 11, pr: p, assigned: []string{"alex"}}
	state := newFlow()
	state.reconcile(r, start)
	state.schedule(start.Add(72 * time.Hour))
	if r.Tab != "active" || !r.Cycles[0].AwaitingDetails || len(state.Jobs) != 0 || r.Cycles[0].Late {
		t.Fatal("timers started before timeline")
	}
	at := start.Add(-30 * time.Minute)
	p.EventsOK = true
	p.Events = []domain.ReviewEvent{{Kind: "assign", ReviewID: 100, Target: "alex", At: at}}
	state.reconcile(r, start)
	if len(r.Cycles) != 1 || r.Cycles[0].AwaitingDetails || !r.Cycles[0].Due.Equal(at.Add(24*time.Hour)) || len(state.Jobs) != 1 {
		t.Fatal("request time not restored")
	}
	p.Events = append(p.Events, domain.ReviewEvent{Kind: "remove", Target: "alex", At: start.Add(time.Minute)}, domain.ReviewEvent{Kind: "assign", Target: "alex", ReviewID: 101, At: start.Add(2 * time.Minute)})
	p.Fetched = start.Add(3 * time.Minute)
	for range 3 {
		state.reconcile(r, p.Fetched)
	}
	if len(r.Cycles) != 2 || r.Cycles[0].Result != "cancelled" || !r.Cycles[1].active() || r.Cycles[1].RequestID != 101 || state.Jobs[0].valid(r.Cycles[0]) {
		t.Fatalf("re-request %+v", r)
	}
	p.Events = append(p.Events, domain.ReviewEvent{Kind: "approved", Actor: "alex", At: start.Add(5 * time.Minute), Commit: "v1", ReviewID: 200})
	r.assigned = nil
	state.reconcile(r, p.Fetched)
	if r.Tab != "done" || !r.Cycles[1].done() {
		t.Fatal("approval")
	}
	p.Events = append(p.Events, domain.ReviewEvent{Kind: "dismissed", At: start.Add(6 * time.Minute), ReviewID: 200})
	state.reconcile(r, p.Fetched)
	if r.Tab != "queue" || r.Cycles[1].RevokedResult != "approved" {
		t.Fatal("dismissal history")
	}
}

func TestReviewScheduledOnlyWhenDue(t *testing.T) {
	a, p := reviewFixture(t, 1)
	ctx := t.Context()
	check := func(want bool) {
		t.Helper()
		due, _, e := a.Store.ReviewDue(ctx, p.ID)
		if e != nil || due != want {
			t.Fatal(due, e)
		}
	}
	check(true)
	if err := a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	check(false)
	v, _ := a.Store.ReadFlow(ctx, p.ID, newFlow(), false)
	for range 10 {
		if err := a.reviewTick(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if next, _ := a.Store.ReadFlow(ctx, p.ID, newFlow(), false); v != next {
		t.Fatal("writes on idle ticks")
	}
	if _, err := a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "assign", Login: "b", IID: 1}); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := a.reviewTick(ctx, p); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := a.Store.SavePulls(ctx, p.ID, nil, domain.PullCache{}); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestReviewRequestChangedAndAnsweredBetweenSyncs(t *testing.T) {
	start := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	p := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 7, AuthorLogin: "writer", CreatedAt: start.Add(-time.Hour), State: "opened"}, HeadSHA: "abc", EventsOK: true, FilesOK: true, Fetched: start,
		Events: []domain.ReviewEvent{{Kind: "assign", Target: "dev", ReviewID: 1, At: start}}}
	s := newFlow()
	r := &FlowRow{pr: p, IID: 7, assigned: []string{"dev"}}
	s.reconcile(r, start)
	p.Events = append(p.Events,
		domain.ReviewEvent{Kind: "remove", Target: "dev", At: start.Add(time.Minute)},
		domain.ReviewEvent{Kind: "assign", Target: "dev", ReviewID: 2, At: start.Add(2 * time.Minute)},
		domain.ReviewEvent{Kind: "changes", Actor: "dev", Submitted: true, ReviewID: 11, At: start.Add(3 * time.Minute), Commit: "abc"})
	r.assigned = nil
	p.Fetched = start.Add(4 * time.Minute)
	for range 3 {
		s.reconcile(r, p.Fetched)
	}
	if r.Tab != "done" || len(r.Cycles) != 2 || r.Cycles[0].Result != "cancelled" || !r.Cycles[0].Finished.Equal(start.Add(time.Minute)) || r.Cycles[1].Finished.Sub(r.Cycles[1].Start) != time.Minute || r.current["dev"] != r.Cycles[1] {
		t.Fatal("two requests must produce two distinct cycles", r.Cycles)
	}
	p.Events = append(p.Events, domain.ReviewEvent{Kind: "approved", Actor: "dev", ReviewID: 12, Submitted: true, At: start.Add(5 * time.Minute), Commit: "abc"})
	s.reconcile(r, start.Add(6*time.Minute))
	if len(r.Cycles) != 3 || r.current["dev"] != r.Cycles[2] || !r.Cycles[2].UnknownStart {
		t.Fatal("latest decision")
	}
	p.Events[4].Kind = "dismissed"
	p.Events = append(p.Events, domain.ReviewEvent{Kind: "dismissed", ReviewID: 12, Actor: "lead", At: start.Add(7 * time.Minute), PreviousResult: "approved"})
	for range 2 {
		s.reconcile(r, start.Add(8*time.Minute))
	}
	if r.Tab != "queue" || len(r.Cycles) != 3 || r.Cycles[2].RevokedResult != "approved" {
		t.Fatal("dismissal restored an obsolete decision")
	}
	// A first import can also arrive after the dismissal.
	fresh := newFlow()
	r = &FlowRow{pr: p, IID: 7}
	for range 2 {
		fresh.reconcile(r, start.Add(9*time.Minute))
	}
	if r.Tab != "queue" || r.Previous != "dev" || r.Cycles[len(r.Cycles)-1].RevokedResult != "approved" {
		t.Fatal("historical dismissal")
	}
}

func TestTeamRequestHasNoPersonalTimer(t *testing.T) {
	s := newFlow()
	now := time.Now().UTC()
	p := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 2, State: "opened"}, RemoteTeams: []string{"api"}, FilesOK: true, EventsOK: true, Fetched: now}
	r := &FlowRow{pr: p, IID: 2}
	s.reconcile(r, now)
	if r.Tab != "active" || len(s.Cycles) > 0 || len(s.Jobs) > 0 {
		t.Fatal("invented team assignment")
	}
	p.RemoteTeams = nil
	s.reconcile(r, now)
	if r.Tab != "queue" {
		t.Fatal(r.Tab)
	}
}

func TestOptionalCommentsAndPreservedDeadline(t *testing.T) {
	at := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	s := newFlow()
	s.Policy.Comments = true
	p := &domain.Pull{MergeRequest: domain.MergeRequest{IID: 42, State: "opened", CreatedAt: at}, FilesOK: true, EventsOK: true, Fetched: at}
	r := &FlowRow{IID: 42, pr: p, assigned: []string{"dev"}}
	s.reconcile(r, at)
	s.Policy.Comments = false
	s.Policy.Hours = 4
	s.Policy.Extra = 5
	x := s.Cycles[0]
	if err := s.extend(x, "dev", at.Add(time.Hour), x.Due); err != nil || !x.Due.Equal(at.Add(36*time.Hour)) {
		t.Fatal("new terms applied to old cycle", err)
	}
	p.Events = []domain.ReviewEvent{{Kind: "review", ReviewID: 11, Actor: "dev", At: at.Add(2 * time.Hour)}}
	r.assigned = nil
	s.reconcile(r, at.Add(3*time.Hour))
	if r.Tab != "done" || x.Result != "review" {
		t.Fatal("comment setting on existing assignment")
	}
}

func TestReviewTimersPauseWhileGitHubTimelineMissing(t *testing.T) {
	a, p := reviewFixture(t, 1)
	p.RepoURL = "https://github.com/example/repo"
	ctx := t.Context()
	rows, _, _, meta, err := a.Store.Pulls(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	pr := rows[0]
	now := time.Now().UTC()
	pr.Remote = []string{"a"}
	pr.Fetched = now
	s := newFlow()
	refresh := func(complete bool) {
		pr.EventsOK = complete
		if err := a.Store.SavePulls(ctx, p.ID, rows, meta); err != nil {
			t.Fatal(err)
		}
		if _, err := a.loadBoard(ctx, p, s, now); err != nil {
			t.Fatal(err)
		}
	}
	refresh(true)
	x := s.Cycles[0]
	due := x.Due
	refresh(false)
	s.schedule(due)
	if x.Late || s.canExtend(x, "a", now) {
		t.Fatal("acted on an incomplete timeline")
	}
	refresh(true)
	s.schedule(due)
	if !x.Late || !x.Due.Equal(due) {
		t.Fatal("timer did not resume with original deadline")
	}
}
