package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"teampulse/internal/app"
	"teampulse/internal/domain"
	"teampulse/internal/zerocracy"
)

// Use the same storage, analysis and HTTP routes as the real project, but
// only a throwaway SQLite database and fabricated logs. Activity counts may
// change with the granularity of the workflow, accepted contribution must not.
func TestAntiGamingRawActivityIsNotAward(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.app.CreateProject(ctx, 0, app.ProjectInput{Name: "antigaming-raw", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	created, merged := now.Add(-5*time.Hour), now.Add(-2*time.Hour)
	review := now.Add(-3 * time.Hour)
	period := app.DefaultPeriod(7, now)
	commits := make([]domain.Commit, 31)
	mrs := make([]domain.MergeRequest, 3)
	for i := range commits {
		commits[i] = domain.Commit{
			SHA: fmt.Sprintf("synthetic-change-%d", i), AuthorName: "Alice", AuthorEmail: "alice@example.test",
			AuthoredAt: created.Add(time.Minute * time.Duration(i)), Message: "feat: same task #999",
			Files: []domain.FileChange{{Path: "feature.go", Additions: 600 / 31}}, Additions: 600 / 31,
		}
	}
	// 600 lines either way; split history has 30x19 and 1x30.
	commits[30].Files[0].Additions = 600 - 30*19
	commits[30].Additions = 600 - 30*19
	for i := range mrs {
		mrs[i] = domain.MergeRequest{IID: i + 1, Title: "One logical result", AuthorLogin: "alice", AuthorName: "Alice",
			CreatedAt: created, MergedAt: &merged, State: "merged", Additions: 200,
			Reviews: []domain.Review{{AuthorLogin: "bob", AuthorName: "Bob", At: review, Comments: 5},
				{AuthorLogin: "alice", AuthorName: "Alice", At: review, Comments: 5},
				{AuthorLogin: "dependabot[bot]", AuthorName: "Bot", At: review, Comments: 5},
				{AuthorLogin: "late-review", AuthorName: "Late", At: now, Comments: 999}},
		}
	}
	single := commits[0]
	single.Additions = 600
	single.Files = []domain.FileChange{{Path: "feature.go", Additions: 600}}
	singleMR := mrs[0]
	singleMR.Additions = 600
	if err = e.app.Store.SaveCommits(ctx, p.ID, []domain.Commit{single}); err != nil {
		t.Fatal(err)
	}
	if err = e.app.Store.SaveMergeRequests(ctx, p.ID, []domain.MergeRequest{singleMR}); err != nil {
		t.Fatal(err)
	}
	if err = e.app.Store.SaveIssues(ctx, p.ID, []domain.Issue{
		{IID: 999, Title: "Big label", Labels: []string{"size::xl"}, CreatedAt: created, ClosedAt: &merged, State: "closed", AssigneeLogin: "alice"},
		{IID: 998, Title: "Stale unknown", CreatedAt: now.AddDate(0, 0, -50), State: "opened", AssigneeLogin: "bob"},
	}); err != nil {
		t.Fatal(err)
	}
	summarize := func(label string, n int, mr int) {
		t.Helper()
		d, err := e.app.Analyze(ctx, p.ID, period, app.Scope{})
		if err != nil {
			t.Fatal(err)
		}
		if d.Snapshot.Summary.Additions != 600 {
			t.Fatalf("%s: intended equivalent volume 600 lines, got %d", label, d.Snapshot.Summary.Additions)
		}
		if d.Snapshot.Summary.Commits != n || d.Snapshot.Summary.MRMerged != mr {
			t.Fatalf("%s: test did not exercise intended activity; commits %d vs %d MR %d vs %d", label, d.Snapshot.Summary.Commits, n, d.Snapshot.Summary.MRMerged, mr)
		}
		if d.Contribution.Total != 0 {
			t.Fatalf("%s: unaccepted raw events changed points: %+v", label, d.Contribution)
		}
		for _, ev := range d.Contribution.Events {
			if ev.Points != 0 {
				t.Fatalf("%s: unexpected points for raw evidence: %+v", label, ev)
			}
		}
		res, body := e.api(t, "GET", fmt.Sprintf("/api/projects/%d/contribution?days=7", p.ID), "")
		var score zerocracy.Contribution
		if res.StatusCode != 200 || json.Unmarshal([]byte(body), &score) != nil || score.Total != 0 {
			t.Fatalf("contribution endpoint disagrees with Analysis (%s): %d %s", label, res.StatusCode, body)
		}
	}
	summarize("one commit and one MR", 1, 1)
	// Refresh the first SHA index and upsert MR before importing remaining segments.
	commits[0].RefreshPaths = true
	if err = e.app.Store.SaveCommits(ctx, p.ID, commits); err != nil {
		t.Fatal(err)
	}
	if err = e.app.Store.SaveMergeRequests(ctx, p.ID, mrs); err != nil {
		t.Fatal(err)
	}
	summarize("31 commits and 3 MR", 31, 3)
	if err = e.app.Store.SaveCommits(ctx, p.ID, commits); err != nil {
		t.Fatal(err)
	}
	if err = e.app.Store.SaveMergeRequests(ctx, p.ID, mrs); err != nil {
		t.Fatal(err)
	}
	summarize("replayed import", 31, 3)
}

// A claimed Git name/address is not identity verification. An unrelated
// signed-in user must not be able to verify authors of someone else's project;
// nor should an owner be able to accidentally verify them via a CSRF request.
func TestAntiGamingAuthorVerificationAuthorization(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "antiid-owner", "secure-password")
	other := e.signup(t, "antiid-other", "secure-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "antiid-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "antigaming-id", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	cs := []domain.Commit{{SHA: "one", AuthoredAt: time.Now(), AuthorName: "Same Name", AuthorEmail: "one@example.test"},
		{SHA: "two", AuthoredAt: time.Now(), AuthorName: "Same Name", AuthorEmail: "two@example.test"}}
	if err = e.app.Store.SaveCommits(ctx, p.ID, cs); err != nil {
		t.Fatal(err)
	}
	check := func(verified bool) {
		t.Helper()
		list, err := e.app.Store.ListAuthors(ctx, p.ID)
		if err != nil || len(list) != 2 {
			t.Fatalf("same name merged distinct claims: %+v %v", list, err)
		}
		for _, a := range list {
			want := a.ID == cs[0].AuthorID && verified
			if a.Verified != want {
				t.Fatalf("author %d verified=%v want=%v", a.ID, a.Verified, want)
			}
		}
	}
	check(false)
	path := fmt.Sprintf("/projects/%d/authors/%d/verify", p.ID, cs[0].AuthorID)
	if r, _ := other.post(path, url.Values{"verified": {"true"}}); r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign verification %d", r.StatusCode)
	}
	res, err := owner.c.PostForm(e.srv.URL+path, url.Values{"verified": {"true"}, "csrf": {"invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("CSRF verification %d", res.StatusCode)
	}
	check(false)
	if r, body := owner.post(path, url.Values{"verified": {"true"}}); r.StatusCode != http.StatusOK {
		t.Fatalf("owner verification %d: %s", r.StatusCode, body)
	}
	check(true)
	apiVerify := fmt.Sprintf("/api/projects/%d/authors/%d/verification", p.ID, cs[1].AuthorID)
	proof := `{"verified":true}`
	if r, _ := e.api(t, http.MethodPut, apiVerify, proof); r.StatusCode != 403 {
		t.Fatalf("service must not certify Git identities: %d", r.StatusCode)
	}
	if r, _ := antiGamingJSON(t, other, http.MethodPut, apiVerify, proof, true); r.StatusCode != 404 && r.StatusCode != 403 {
		t.Fatalf("foreign API verification %d", r.StatusCode)
	}
	if r, _ := antiGamingJSON(t, owner, http.MethodPut, apiVerify, proof, false); r.StatusCode != 403 {
		t.Fatalf("cookie API verification without CSRF %d", r.StatusCode)
	}
	check(true)
	if r, body := antiGamingJSON(t, owner, http.MethodPut, apiVerify, proof, true); r.StatusCode != 204 {
		t.Fatalf("owner API verification refused: %d %s", r.StatusCode, body)
	}
	mergePath := fmt.Sprintf("/api/projects/%d/authors/merge", p.ID)
	merge := fmt.Sprintf(`{"target_id":%d,"source_id":%d}`, cs[0].AuthorID, cs[1].AuthorID)
	if r, _ := e.api(t, http.MethodPost, mergePath, merge); r.StatusCode != 403 {
		t.Fatalf("service must not merge identities: %d", r.StatusCode)
	}
	if r, _ := antiGamingJSON(t, other, http.MethodPost, mergePath, merge, true); r.StatusCode != 404 && r.StatusCode != 403 {
		t.Fatalf("foreign API merge %d", r.StatusCode)
	}
	if r, _ := antiGamingJSON(t, owner, http.MethodPost, mergePath, merge, false); r.StatusCode != 403 {
		t.Fatalf("cookie API merge without CSRF %d", r.StatusCode)
	}
	if list, err := e.app.Store.ListAuthors(ctx, p.ID); err != nil || len(list) != 2 || !list[0].Verified || !list[1].Verified {
		t.Fatalf("identity state changed after denied operations: %+v %v", list, err)
	}
	// A genuine owner can still explicitly join the two verified claims.
	if r, body := antiGamingJSON(t, owner, http.MethodPost, mergePath, merge, true); r.StatusCode != 204 {
		t.Fatalf("owner API merge refused %d %s", r.StatusCode, body)
	}
	if list, err := e.app.Store.ListAuthors(ctx, p.ID); err != nil || len(list) != 1 || list[0].ID != cs[0].AuthorID || !list[0].Verified {
		t.Fatalf("authorized merge did not preserve confirmed target: %+v %v", list, err)
	}
}

// Use genuine cookie authentication and omit the CSRF token if requested.
// The test server's service bearer token is deliberately not used in this helper.
func antiGamingJSON(t *testing.T, u *user, method, path, payload string, withCSRF bool) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, u.e.srv.URL+path, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if withCSRF {
		req.Header.Set("X-CSRF-Token", u.csrf)
	}
	res, err := u.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body)
}

func antiGamingBearerWeb(t *testing.T, e *env, path string, form url.Values) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer api-token")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res.StatusCode
}

// Exercise owner attestation, preapproved root budget, stale concurrent
// close, multi-artifact workflow, duplicate evidence, immutable reports and
// bounded explicit correction without relying solely on unit-level validators.
func TestAntiGamingAcceptedBudgetAndHistory(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "antiscore-owner", "secure-password")
	other := e.signup(t, "antiscore-other", "secure-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "antiscore-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "antigaming-budget", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	raw := []domain.Commit{{SHA: "raw-a", AuthoredAt: time.Now().Add(-time.Hour), AuthorName: "Alice", AuthorEmail: "alice@example.test"},
		{SHA: "raw-b", AuthoredAt: time.Now().Add(-time.Hour), AuthorName: "Bob", AuthorEmail: "bob@example.test"}}
	if err = e.app.Store.SaveCommits(ctx, p.ID, raw); err != nil {
		t.Fatal(err)
	}
	aid, bid := raw[0].AuthorID, raw[1].AuthorID
	if err = e.app.Store.SetAuthorVerified(ctx, p.ID, aid, true); err != nil {
		t.Fatal(err)
	}
	if err = e.app.Store.SetAuthorVerified(ctx, p.ID, bid, true); err != nil {
		t.Fatal(err)
	}
	team := domain.Team{ProjectID: p.ID, Name: "Original team", MemberIDs: []int64{aid}}
	if err = e.app.Store.SaveTeam(ctx, &team); err != nil {
		t.Fatal(err)
	}

	path := fmt.Sprintf("/projects/%d/board", p.ID)
	adminBoard := func() domain.Board {
		t.Helper()
		b, err := e.app.Store.LoadBoard(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	post := func(action string, v url.Values, ok bool) (*http.Response, string) {
		t.Helper()
		v.Set("action", action)
		v.Set("revision", fmt.Sprint(adminBoard().Revision))
		r, body := owner.post(path, v)
		if ok && r.StatusCode != 200 || !ok && r.StatusCode < 400 {
			t.Fatalf("%s expected success=%v; got %d", action, ok, r.StatusCode)
		}
		return r, body
	}
	add := func(name string, points int, assignee, parent int64) int64 {
		t.Helper()
		id := adminBoard().NextID
		form := url.Values{"column": {"1"}, "title": {name}, "points": {fmt.Sprint(points)}, "author": {fmt.Sprint(assignee)}}
		if parent != 0 {
			form.Set("result", fmt.Sprint(parent))
		}
		post("card-add", form, true)
		b := adminBoard()
		if b.Card(id) == nil {
			t.Fatalf("new card %d not found", id)
		}
		return id
	}
	approve := func(card, assignee int64) {
		t.Helper()
		post("card-approve-plan", url.Values{"card": {fmt.Sprint(card)}, "author": {fmt.Sprint(assignee)}, "reason": {"approved before work"}}, true)
	}
	acceptance := func(card, assignee int64, kind, ref, note string) url.Values {
		b := adminBoard()
		return url.Values{"card": {fmt.Sprint(card)}, "title": {b.Card(card).Title}, "author": {fmt.Sprint(assignee)}, "column": {"3"}, "confirmed": {"1"}, "evidence_kind": {kind}, "evidence_ref": {ref}, "evidence_note": {note}}
	}
	readTotal := func(scope app.Scope, want int) {
		t.Helper()
		d, err := e.app.Analyze(ctx, p.ID, app.DefaultPeriod(7, time.Now()), scope)
		if err != nil {
			t.Fatal(err)
		}
		if d.Contribution.Total != want {
			t.Fatalf("scope %+v: want %d, result %+v", scope, want, d.Contribution)
		}
	}
	ledger := func() []domain.ScoreResultEvent {
		t.Helper()
		ev, err := e.app.Store.ListScoreResults(ctx, p.ID, time.Now().Add(24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	root := add("Implementation + documentation", 8, aid, 0)
	child := add("Documentation and pair work", 3, bid, root)
	post("card-close", acceptance(root, aid, "artifact", "doc:release-42", "reviewed spec"), false) // no approved budget yet
	readTotal(app.Scope{}, 0)
	approve(root, aid)
	approve(child, bid)
	post("card-close", acceptance(root, aid, "artifact", "doc:release-42", "reviewed spec"), false) // open subtask
	post("card-close", acceptance(child, bid, "subtask", "", "validated documented behavior"), true)
	readTotal(app.Scope{}, 0)
	// Ordinary edit cannot reprice a locked result, irrespective of whether
	// the handler rejects the whole edit or ignores edits to locked fields.
	if r, _ := owner.post(path, url.Values{"action": {"card-edit"}, "revision": {fmt.Sprint(adminBoard().Revision)},
		"card": {fmt.Sprint(root)}, "column": {"1"}, "title": {"Implementation + documentation"}, "points": {"900"}, "author": {fmt.Sprint(bid)}}); r.StatusCode != 200 && r.StatusCode < 400 {
		t.Fatalf("locked edit status: %d", r.StatusCode)
	}
	b := adminBoard()
	rc := b.Card(root)
	if rc.Points != 8 || rc.AssigneeID != aid {
		t.Fatalf("locked plan was overwritten: %+v", rc)
	}
	// A genuine rescope requires a separate documented proposal and a second
	// explicit confirmation; a pending change neither alters points nor permits
	// acceptance. Restore the original budget by another visible plan version.
	propose := func(points int, reason string) {
		t.Helper()
		post("card-propose-plan", url.Values{"card": {fmt.Sprint(root)}, "new_points": {fmt.Sprint(points)}, "new_author": {fmt.Sprint(aid)}, "reason": {reason}}, true)
	}
	confirm := func(ok bool) {
		t.Helper()
		post("card-confirm-plan", url.Values{"card": {fmt.Sprint(root)}, "confirmed": {map[bool]string{true: "1", false: "0"}[ok]}}, ok)
	}
	propose(9, "Scope genuinely expanded")
	b = adminBoard()
	if b.Card(root).Points != 8 || b.Card(root).PendingPlan == nil {
		t.Fatalf("proposal silently rewrote active plan: %+v", b.Card(root))
	}
	post("card-close", acceptance(root, aid, "artifact", "doc:release-42", "reviewed spec"), false)
	confirm(false)
	confirm(true)
	b = adminBoard()
	if b.Card(root).Points != 9 || b.Card(root).PlanVersion < 2 || b.Card(root).PendingPlan != nil {
		t.Fatalf("confirmed rescope not reflected: %+v", b.Card(root))
	}
	propose(8, "Verified scope restored")
	confirm(true)
	b = adminBoard()
	if b.Card(root).Points != 8 || b.Card(root).PlanVersion < 3 {
		t.Fatalf("restored budget missing version: %+v", b.Card(root))
	}
	// Even authenticated owner must supply evidence and cannot bypass the
	// verified workflow by calling the old delivery acceptance endpoint.
	acceptPath := fmt.Sprintf("/api/projects/%d/delivery/accept", p.ID)
	bare := fmt.Sprintf(`{"card_id":%d,"author_id":%d,"accepted_at":%q}`, root, aid, time.Now().UTC().Format(time.RFC3339))
	if r, _ := antiGamingJSON(t, owner, http.MethodPut, acceptPath, bare, false); r.StatusCode != 403 {
		t.Fatalf("acceptance allowed without CSRF: %d", r.StatusCode)
	}
	if r, _ := antiGamingJSON(t, other, http.MethodPut, acceptPath, bare, true); r.StatusCode != 404 && r.StatusCode != 403 {
		t.Fatalf("foreign accept: %d", r.StatusCode)
	}
	if r, body := antiGamingJSON(t, owner, http.MethodPut, acceptPath, bare, true); r.StatusCode < 400 {
		t.Fatalf("legacy API bypassed evidence requirement: %d %s", r.StatusCode, body)
	}
	completeProof := fmt.Sprintf(`{"card_id":%d,"author_id":%d,"confirmed":true,"evidence_kind":"artifact","evidence_ref":"doc:release-42","evidence_note":"reviewed spec"}`, root, aid)
	if r, _ := e.api(t, http.MethodPut, acceptPath, completeProof); r.StatusCode < 400 {
		t.Fatalf("machine bearer accepted valid owner-only proof: %d", r.StatusCode)
	}
	if status := antiGamingBearerWeb(t, e, path, url.Values{"action": {"card-propose-plan"}, "card": {fmt.Sprint(root)}, "revision": {fmt.Sprint(adminBoard().Revision)}, "new_points": {"90"}, "new_author": {fmt.Sprint(aid)}, "reason": {"non-owner attempt"}, "csrf": {owner.csrf}}); status != 303 && status != 403 && status != 401 {
		t.Fatalf("service repricing bypass: %d", status)
	}
	readTotal(app.Scope{}, 0)

	// Two retries of the same card acceptance, simulated browser tabs.
	form := acceptance(root, aid, "artifact", "doc:release-42", "reviewed spec")
	form.Set("action", "card-close")
	form.Set("revision", fmt.Sprint(adminBoard().Revision))
	form.Set("csrf", owner.csrf)
	ch := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			r, err := owner.c.PostForm(e.srv.URL+path, form)
			if err != nil {
				ch <- 0
				return
			}
			io.Copy(io.Discard, r.Body)
			r.Body.Close()
			ch <- r.StatusCode
		}()
	}
	a1, a2 := <-ch, <-ch
	if a1 != 200 && a2 != 200 || a1 == 0 || a2 == 0 {
		t.Fatalf("concurrent accepts must complete one: %d %d", a1, a2)
	}
	readTotal(app.Scope{}, 8)
	events := ledger()
	if len(events) != 2 {
		t.Fatalf("expected paired allocation, got %+v", events)
	}
	var accepted domain.ScoreResultEvent
	for _, event := range events {
		want := 3
		if event.AuthorID == aid {
			want = 5
			accepted = event
		} else if event.AuthorID != bid {
			t.Fatalf("unexpected recipient %+v", event)
		}
		if event.Points != want || event.Budget != 8 || event.Legacy || event.PolicyVersion == 0 || event.AcceptedBy != u.ID {
			t.Fatalf("invalid accepted allocation %+v", event)
		}
	}
	if accepted.EventKey == "" || events[0].ResultKey != events[1].ResultKey || events[0].PolicyVersion != events[1].PolicyVersion {
		t.Fatalf("allocation split across roots or versions: %+v", events)
	}
	// Same evidence ID cannot be paid again via another standalone card.
	duplicate := add("Duplicate of released artifact", 8, aid, 0)
	approve(duplicate, aid)
	post("card-close", acceptance(duplicate, aid, "artifact", "DOC:release-42", "duplicate artifact"), false)
	readTotal(app.Scope{}, 8)
	// A real zero-point documented result should not be treated as spam.
	zero := add("Release notes", 0, 0, 0)
	approve(zero, 0)
	post("card-close", acceptance(zero, 0, "artifact", "doc:release-notes", "notes approved"), true)
	readTotal(app.Scope{}, 8)
	events = ledger()
	if len(events) != 3 {
		t.Fatalf("zero-point acceptance lost or double paid: %+v", events)
	}
	period := app.DefaultPeriod(7, time.Now())
	stored, err := e.app.GenerateReport(ctx, p.ID, period, 0, "antigaming-test")
	if err != nil {
		t.Fatal(err)
	}
	rules := zerocracy.DefaultPolicy()
	rules.MRMerged = 100
	policyJSON, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.app.Store.SaveScoringPolicy(ctx, p.ID, string(policyJSON)); err != nil {
		t.Fatal(err)
	}
	readTotal(app.Scope{}, 8)
	// Ensure acceptance and membership removal land in distinct DB seconds.
	if wait := time.Until(accepted.At.Add(2 * time.Second)); wait > 0 {
		time.Sleep(wait)
	}
	team.MemberIDs = []int64{bid}
	teamPath := fmt.Sprintf("/api/projects/%d/teams", p.ID)
	deletePath := fmt.Sprintf("%s/%d", teamPath, team.ID)
	roster, err := json.Marshal(team)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := e.api(t, http.MethodPost, teamPath, string(roster)); r.StatusCode != 403 {
		t.Fatalf("service roster rewrite %d", r.StatusCode)
	}
	if r, _ := e.api(t, http.MethodDelete, deletePath, ""); r.StatusCode != 403 {
		t.Fatalf("service team delete %d", r.StatusCode)
	}
	if r, _ := antiGamingJSON(t, other, http.MethodPost, teamPath, string(roster), true); r.StatusCode != 404 && r.StatusCode != 403 {
		t.Fatalf("foreign roster rewrite %d", r.StatusCode)
	}
	if r, _ := antiGamingJSON(t, owner, http.MethodPost, teamPath, string(roster), false); r.StatusCode != 403 {
		t.Fatalf("roster edit without CSRF %d", r.StatusCode)
	}
	if r, _ := antiGamingJSON(t, owner, http.MethodDelete, deletePath, "", false); r.StatusCode != 403 {
		t.Fatalf("team delete without CSRF %d", r.StatusCode)
	}
	oldTeam, err := e.app.Store.GetTeam(ctx, p.ID, team.ID)
	if err != nil || len(oldTeam.MemberIDs) != 1 || oldTeam.MemberIDs[0] != aid {
		t.Fatalf("denied roster operation changed state %+v %v", oldTeam, err)
	}
	if r, body := antiGamingJSON(t, owner, http.MethodPost, teamPath, string(roster), true); r.StatusCode != 200 {
		t.Fatalf("owner roster edit failed %d %s", r.StatusCode, body)
	}
	readTotal(app.Scope{TeamID: team.ID}, 5)
	correctPath := fmt.Sprintf("/projects/%d/scoring/correct", p.ID)
	correction := func(nonce, delta, csrf string) url.Values {
		return url.Values{"event": {accepted.EventKey}, "nonce": {nonce}, "delta": {delta}, "reason": {"Correction after documented follow-up"}, "csrf": {csrf}}
	}
	if r, _ := other.post(correctPath, correction("foreign", "-2", other.csrf)); r.StatusCode != 404 && r.StatusCode != 403 {
		t.Fatalf("foreign correction allowed: %d", r.StatusCode)
	}
	if r, _ := owner.post(correctPath, correction("csrf", "-2", "invalid")); r.StatusCode != 403 {
		t.Fatalf("bad-CSRF correction allowed: %d", r.StatusCode)
	}
	if status := antiGamingBearerWeb(t, e, correctPath, correction("service", "-2", owner.csrf)); status != 303 && status != 401 && status != 403 {
		t.Fatalf("service correction bypass: %d", status)
	}
	readTotal(app.Scope{}, 8)
	if r, _ := owner.post(correctPath, correction("bounded-test", "-2", owner.csrf)); r.StatusCode != 200 {
		t.Fatalf("legitimate correction rejected: %d", r.StatusCode)
	}
	if r, _ := owner.post(correctPath, correction("bounded-test", "-2", owner.csrf)); r.StatusCode != 409 {
		t.Fatalf("replayed correction should conflict, got %d", r.StatusCode)
	}
	if r, _ := owner.post(correctPath, correction("too-large", "-99", owner.csrf)); r.StatusCode < 400 {
		t.Fatalf("correction allowed negative total: %d", r.StatusCode)
	}

	readTotal(app.Scope{}, 6)
	readTotal(app.Scope{TeamID: team.ID}, 3)
	data, _, err := e.app.LoadReport(ctx, stored.ID)
	if err != nil || data.Contribution.Total != 8 {
		t.Fatalf("archived report rewritten: %v %v", data, err)
	}
}

// A merge without a formal, independent approval on the final revision is
// deliberately not evidence of accepted code. Closing an issue in a provider
// is a different workflow; it can support one owner-attested root, never extra raw points.
func TestAntiGamingPRAndIssueEvidence(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "antievidence-owner", "secure-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "antievidence-owner")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "antigaming-evidence", RepoURL: e.repo,
		Provider: domain.ProviderT1Code, ProviderURL: "http://127.0.0.1:1", ProviderProjectID: "42"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	create, merge, review := now.Add(-3*time.Hour), now.Add(-time.Hour), now.Add(-2*time.Hour)
	issue := domain.Issue{IID: 77, Title: "External issue", AssigneeLogin: "alice", AssigneeName: "Alice", AuthorLogin: "alice", CreatedAt: create, State: "opened", Labels: []string{"size::xl"}}
	if err = e.app.Store.SaveIssues(ctx, p.ID, []domain.Issue{issue}); err != nil {
		t.Fatal(err)
	}
	var aid int64
	authors, err := e.app.Store.ListAuthors(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range authors {
		if a.Login == "alice" {
			aid = a.ID
		}
	}
	if aid == 0 {
		t.Fatal("fixture author missing")
	}
	if err = e.app.Store.SetAuthorVerified(ctx, p.ID, aid, true); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/projects/%d/board", p.ID)
	bd := func() domain.Board {
		t.Helper()
		b, err := e.app.Store.LoadBoard(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	post := func(action string, f url.Values, ok bool) {
		t.Helper()
		f.Set("action", action)
		f.Set("revision", fmt.Sprint(bd().Revision))
		r, _ := owner.post(path, f)
		if ok && r.StatusCode != 200 || !ok && r.StatusCode < 400 {
			t.Fatalf("%s ok=%v got %d for %v", action, ok, r.StatusCode, f)
		}
	}
	closeForm := func(card int64, kind, ref string) url.Values {
		b := bd()
		return url.Values{"card": {fmt.Sprint(card)}, "author": {fmt.Sprint(aid)}, "column": {"3"}, "title": {b.Card(card).Title},
			"confirmed": {"1"}, "evidence_kind": {kind}, "evidence_ref": {ref}, "evidence_note": {"independent acceptance criteria satisfied"}}
	}
	check := func(want int) {
		t.Helper()
		d, err := e.app.Analyze(ctx, p.ID, app.DefaultPeriod(7, now), app.Scope{})
		if err != nil || d.Contribution.Total != want {
			t.Fatalf("expected %d, got %+v err=%v", want, d, err)
		}
	}
	ic := bd().NextID
	post("issue-link", url.Values{"issue": {"77"}}, true)
	post("card-approve-plan", url.Values{"card": {fmt.Sprint(ic)}, "author": {fmt.Sprint(aid)}, "points": {"7"}}, true)
	post("card-close", closeForm(ic, "issue", "77"), false)
	check(0)
	issue.ClosedAt = &merge
	issue.State = "closed"
	if err = e.app.Store.SaveIssues(ctx, p.ID, []domain.Issue{issue}); err != nil {
		t.Fatal(err)
	}
	post("card-close", closeForm(ic, "issue", "77"), true)
	check(7)
	post("card-delete", url.Values{"card": {fmt.Sprint(ic)}}, true)
	post("issue-link", url.Values{"issue": {"77"}}, false)
	issue.ClosedAt = nil
	issue.State = "opened"
	if err = e.app.Store.SaveIssues(ctx, p.ID, []domain.Issue{issue}); err != nil {
		t.Fatal(err)
	}
	check(7)
	pr := bd().NextID
	post("card-add", url.Values{"column": {"1"}, "title": {"One merged change"}, "points": {"10"}, "author": {fmt.Sprint(aid)}}, true)
	post("card-approve-plan", url.Values{"card": {fmt.Sprint(pr)}, "author": {fmt.Sprint(aid)}}, true)
	mr := domain.MergeRequest{IID: 12, Title: "One merged change", AuthorLogin: "alice", AuthorName: "Alice", CreatedAt: create, MergedAt: &merge, State: "merged", HeadRevision: "new-sha", ReviewsComplete: true}
	save := func() {
		t.Helper()
		if err = e.app.Store.SaveMergeRequests(ctx, p.ID, []domain.MergeRequest{mr}); err != nil {
			t.Fatal(err)
		}
	}
	event := func(login, kind, sha, key string, at time.Time) domain.Review {
		return domain.Review{AuthorLogin: login, AuthorName: login, Kind: kind, Revision: sha, EventKey: key, At: at, Comments: 999}
	}
	valid := event("bob", "approved", "new-sha", "r1", review)
	cases := []struct {
		name     string
		complete bool
		reviews  []domain.Review
	}{
		{"ordinary comment", true, []domain.Review{event("bob", "comment", "new-sha", "ordinary", review)}},
		{"aggregated legacy", true, []domain.Review{event("bob", "", "", "", review)}},
		{"partial sync", false, []domain.Review{valid}},
		{"self approval", true, []domain.Review{event("alice", "approved", "new-sha", "self", review)}},
		{"bot approval", true, []domain.Review{event("dependabot[bot]", "approved", "new-sha", "bot", review)}},
		{"late approval", true, []domain.Review{event("bob", "approved", "new-sha", "late", now)}},
		{"previous revision", true, []domain.Review{event("bob", "approved", "old-sha", "prior", review)}},
		{"changes requested", true, []domain.Review{event("bob", "changes", "new-sha", "change", review)}},
		{"dismissed approval", true, []domain.Review{valid, event("bob", "dismissed", "new-sha", "dismiss", review.Add(time.Minute))}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mr.ReviewsComplete = c.complete
			mr.Reviews = c.reviews
			save()
			post("card-close", closeForm(pr, "pr", "12"), false)
			check(7)
		})
	}
	mr.ReviewsComplete = true
	mr.Reviews = []domain.Review{valid, valid}
	save()
	post("card-close", closeForm(pr, "pr", "12"), true)
	check(17)
	mr.MergedAt = nil
	mr.State = "opened"
	save()
	check(17) // no automatic penalty; explicit correction only

	// A second accepted result comprised of three legitimate PRs must still
	// allocate only its predefined budget, and those PRs must not be reused
	// via a standalone card after being linked to an issue.
	for _, iid := range []int{20, 21, 22} {
		mr.IID = iid
		mr.Title = "Segment of one new work item"
		mr.MergedAt = &merge
		mr.State = "merged"
		mr.Reviews = []domain.Review{valid}
		save()
	}
	issue.IID = 78
	issue.Title = "One result with three PRs"
	issue.ClosedAt = &merge
	issue.State = "closed"
	if err = e.app.Store.SaveIssues(ctx, p.ID, []domain.Issue{issue}); err != nil {
		t.Fatal(err)
	}
	multi := bd().NextID
	post("issue-link", url.Values{"issue": {"78"}}, true)
	post("card-approve-plan", url.Values{"card": {fmt.Sprint(multi)}, "author": {fmt.Sprint(aid)}, "points": {"10"}}, true)
	withThree := closeForm(multi, "issue", "78")
	withThree.Set("linked_prs", "20, 21, 22, #20") // repeat reference is canonicalized.
	post("card-close", withThree, true)
	check(27) // +10, the same accepted budget as the earlier one-PR result.
	rows, err := e.app.Store.ListScoreResults(ctx, p.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.ResultKey == "issue:78" {
			found = true
			if r.Points != 10 || len(r.PRIDs) != 3 || r.PRIDs[0] != 20 || r.PRIDs[1] != 21 || r.PRIDs[2] != 22 {
				t.Fatalf("linked PR allocation: %+v", r)
			}
		}
	}
	if !found {
		t.Fatal("accepted multi-PR root missing from ledger")
	}
	dup := bd().NextID
	post("card-add", url.Values{"column": {"1"}, "title": {"Try to claim same PR twice"}, "points": {"10"}, "author": {fmt.Sprint(aid)}}, true)
	post("card-approve-plan", url.Values{"card": {fmt.Sprint(dup)}, "author": {fmt.Sprint(aid)}}, true)
	post("card-close", closeForm(dup, "pr", "21"), false)
	check(27)
}
