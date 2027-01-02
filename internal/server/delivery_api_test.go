package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"teampulse/internal/analysis"
	"teampulse/internal/app"
	"teampulse/internal/domain"
)

func TestDeliveryAPI(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner := e.signup(t, "delivery-api-owner", "secure-password")
	u, _, err := e.app.Store.UserByLogin(ctx, "delivery-api-owner")
	if err != nil {
		t.Fatal(err)
	}
	project, err := e.app.CreateProject(ctx, u.ID, app.ProjectInput{Name: "delivery-api", RepoURL: e.repo})
	if err != nil {
		t.Fatal(err)
	}
	id := project.ID
	now := time.Now().UTC().Truncate(time.Second)
	authors := []domain.Commit{{SHA: "1", Message: "feat: release\n\nAI-Mode: agent", AuthorName: "Alice", AuthorEmail: "a@example.org", AuthoredAt: now}, {SHA: "2", AuthorName: "Boris", AuthorEmail: "b@example.org", AuthoredAt: now}, {SHA: "3", AuthorName: "ci[bot]", AuthoredAt: now}}
	if err := e.app.Store.SaveCommits(ctx, id, authors); err != nil {
		t.Fatal(err)
	}
	board := domain.NewBoard()
	board.Columns[0].Cards = []domain.BoardCard{{ID: 4, Title: "Задача", Points: 8, AssigneeID: authors[0].AuthorID}}
	board.NextID = 5
	if err := e.app.Store.SetAuthorVerified(ctx, id, authors[0].AuthorID, true); err != nil {
		t.Fatal(err)
	}
	if err := board.ApprovePlan(4, u.ID, []domain.Author{{ID: authors[0].AuthorID, Verified: true}}, now, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Store.SaveBoard(ctx, id, board, nil, nil); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/projects/%d/delivery", id)
	put := func(kind, body string, want int) {
		t.Helper()
		resp, reply := e.api(t, http.MethodPut, path+"/"+kind, body)
		if resp.StatusCode != want {
			t.Fatalf("%s: %d %s", kind, resp.StatusCode, reply)
		}
	}
	stamp := func(hours int) string { return now.Add(time.Duration(hours) * time.Hour).Format(time.RFC3339) }
	aid, bid := authors[0].AuthorID, authors[1].AuthorID
	accept := fmt.Sprintf(`{"card_id":4,"author_id":%d,"confirmed":true,"evidence_kind":"artifact","evidence_ref":"doc:delivery","evidence_note":"Приняты критерии"}`, aid)
	put("accept", accept, 400) // service credentials cannot attest
	acceptAsOwner := func(payload string, want int) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, e.srv.URL+path+"/accept", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", owner.csrf)
		resp, err := owner.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		reply, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("owner acceptance: %d %s", resp.StatusCode, reply)
		}
	}
	acceptAsOwner(accept, 204)
	acceptAsOwner(accept, 204)
	acceptAsOwner(strings.Replace(accept, fmt.Sprintf(`"author_id":%d`, aid), fmt.Sprintf(`"author_id":%d`, bid), 1), 409)
	work := fmt.Sprintf(`{"card_id":4,"author_id":%d,"started_at":%q,"ended_at":%q}`, aid, stamp(-4), stamp(-2))
	put("work", work, 204)
	put("verify", `{"card_id":4}`, 204)
	put("work", work, 204)
	for _, other := range []int64{aid, authors[2].AuthorID, 99999, bid} {
		status := 400
		if other == bid {
			status = 204
		}
		put("reviews", fmt.Sprintf(`{"ref":"!1","author_id":%d,"ready_at":%q,"reviewer_id":%d,"reviewed_at":%q}`, aid, stamp(-5), other, stamp(-2)), status)
	}
	put("releases", fmt.Sprintf(`{"ref":"v1","released_at":%q}`, stamp(1)), 400)
	put("releases", fmt.Sprintf(`{"ref":"v1","released_at":%q}`, stamp(-400)), 204)
	put("releases", fmt.Sprintf(`{"ref":"v1","released_at":%q,"incident_at":%q,"incident_kind":"rollback"}`, stamp(-400), stamp(-390)), 204)
	resp, body := e.api(t, "GET", path, "")
	var data domain.DeliveryData
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &data) != nil || len(data.Tasks) != 1 || len(data.Tasks[0].Work) != 1 || len(data.Reviews) != 1 || len(data.Changes) != 1 {
		t.Fatalf("журнал: %s", body)
	}
	d, err := e.app.Analyze(ctx, id, app.DefaultPeriod(30, now), app.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	sm := d.Snapshot.Summary
	for _, evidence := range []string{`{"mode":"human","tool":"codex"}`, `{"mode":"agent","tool":"invalid"}`, `{"mode":"bot"}`, `{"tests":"ok"}`, `{"risk":"critical"}`, `{"security":"ok"}`, `{"fix_minutes":-1}`, `{"prompt":"private"}`} {
		put("releases", fmt.Sprintf(`{"ref":"1","released_at":%q,"evidence":%s}`, stamp(-400), evidence), 400)
	}
	put("reviews", fmt.Sprintf(`{"ref":"1","author_id":%d,"ready_at":%q,"reviewer_id":%d,"reviewed_at":%q}`, aid, stamp(-1600), bid, stamp(-401)), 204)
	put("releases", fmt.Sprintf(`{"ref":"1","author_id":%d,"released_at":%q,"evidence":{"risk":"high","tests":"passed","security":"passed","fix_minutes":0}}`, aid, stamp(-400)), 204)
	put("releases", fmt.Sprintf(`{"ref":"1","author_id":%d,"released_at":%q,"incident_at":%q,"incident_kind":"rollback"}`, aid, stamp(-400), stamp(-390)), 204)
	check := func(want int) {
		t.Helper()
		resp, body := e.api(t, "GET", fmt.Sprintf("/api/projects/%d/metrics?days=30", id), "")
		var result struct {
			Agents *analysis.AgentProfile `json:"agents"`
		}
		if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &result) != nil || result.Agents == nil {
			t.Fatalf("metrics: %s", body)
		}
		a := result.Agents
		if a.Total != 2 || a.FromGit != 1 || len(a.Groups) != 2 || a.Git.Agent != 1 {
			t.Fatalf("%+v", a)
		}
		g := a.Groups[1]
		if g.Mode != "agent" || g.Verified != want || g.Incidents.Count != 1 || g.FixMinutes.Median == nil || *g.FixMinutes.Median != 0 {
			t.Fatalf("%+v", g)
		}
	}
	check(1)
	put("reviews", fmt.Sprintf(`{"ref":"1","author_id":%d,"ready_at":%q,"reviewer_id":%d,"reviewed_at":%q}`, aid, stamp(-410), bid, stamp(-399)), 204)
	check(0)
	personal, err := e.app.Analyze(ctx, id, app.DefaultPeriod(30, now), app.Scope{AuthorID: aid})
	if err != nil || personal.Agents != nil {
		t.Fatal("личный профиль содержит командную оценку ИИ", err)
	}

	if d.Contribution.Total != 8 || sm.PersonHoursPerTask == nil || *sm.PersonHoursPerTask != 2 || sm.HumanReviewMedianH == nil || *sm.HumanReviewMedianH != 3 || sm.Regression14Share == nil || *sm.Regression14Share != 100 {
		t.Fatalf("ошибка учёта: %+v", sm)
	}
}
