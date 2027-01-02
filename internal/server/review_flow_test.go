package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestReviewWebhook(t *testing.T) {
	e := newEnv(t)
	p := domain.Project{Name: "signed", RepoURL: "https://github.com/test/repo"}
	if err := e.app.Store.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_WEBHOOK_SECRET", "secret")
	body := `{"repository":{"full_name":"test/repo"},"pull_request":{"number":4}}`
	for _, code := range []int{403, 202, 202} {
		req, _ := http.NewRequest("POST", fmt.Sprintf("%s/hooks/github/%d", e.srv.URL, p.ID), strings.NewReader(body))
		req.Header.Set("X-GitHub-Delivery", "delivery")
		if code == 202 {
			mac := hmac.New(sha256.New, []byte("secret"))
			mac.Write([]byte(body))
			req.Header.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != code {
			t.Fatal(resp.StatusCode)
		}
	}
	n, iid, err := e.app.Store.PendingHook(t.Context(), p.ID)
	if err != nil || n != 1 || iid != 4 {
		t.Fatal(n, iid, err)
	}
}

func TestReviewPermissionsOverHTTP(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "not-public-test-token")
	t.Setenv("TELEGRAM_BOT_USERNAME", "teampulse_test")
	e := newEnv(t)
	ctx := t.Context()
	owner := e.signup(t, "owner-test", "owner-test-password")
	lead := e.signup(t, "lead-test", "lead-test-password")
	dev := e.signup(t, "dev-test", "dev-test-password")
	account, _, err := e.app.Store.UserByLogin(ctx, "owner-test")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Project{Name: "scoped", RepoURL: e.repo, OwnerID: account.ID}
	if err = e.app.Store.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pr := &domain.Pull{
		MergeRequest: domain.MergeRequest{IID: 4, Title: "Scoped PR", AuthorLogin: "writer", CreatedAt: now.Add(-time.Hour), State: "opened"},
		FilesOK:      true, EventsOK: true, Fetched: now,
		Changes: []domain.PullFile{{FileChange: domain.FileChange{Path: "main.go", Additions: 5}}},
		History: map[string]*domain.Experience{"alex": {Files: 1, Last: now}, "stranger": {Files: 1, Last: now}},
	}
	if err = e.app.Store.SavePulls(ctx, p.ID, []*domain.Pull{pr}, domain.PullCache{}); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf("/projects/%d/settings", p.ID)
	if resp, body := owner.get(settings); resp.StatusCode != 200 || !strings.Contains(body, "BotFather") || strings.Contains(body, "not-public-test-token") {
		t.Fatal("settings missing or leaked token")
	}
	if resp, body := owner.post(settings+"/telegram", url.Values{"bot_token": {"test-invalid-private-token"}}); resp.StatusCode != 400 || strings.Contains(body, "test-invalid-private-token") {
		t.Fatal("bad token reflected or accepted", resp.StatusCode)
	}
	if resp, _ := dev.post(settings+"/telegram", url.Values{"disconnect": {"yes"}}); resp.StatusCode != 404 {
		t.Fatal("non-owner bot configuration", resp.StatusCode)
	}
	path := fmt.Sprintf("/projects/%d/reviews", p.ID)
	call := func(u *user, csrf, body string, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", e.srv.URL+"/api"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Content-Type", "application/json")
		resp, err := u.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s: want %d, got %d: %.250s, %v", body, want, resp.StatusCode, data, err)
		}
		if strings.Contains(string(data), "not-public-test-token") {
			t.Fatal("bot credentials in response")
		}
		return string(data)
	}
	if resp, _ := dev.get(path); resp.StatusCode != 404 {
		t.Fatal("project discoverable before invite")
	}
	call(dev, dev.csrf, "{}", 404)
	call(owner, "", "{}", 403)
	call(owner, owner.csrf, `{"Action":"member","Member":{"Login":"lead","Name":"Lead","User":"lead-test","Role":"manager","Team":"API"}}`, 200)
	call(owner, owner.csrf, `{"Action":"member","Member":{"Login":"alex","Name":"Alex","User":"dev-test","Role":"developer","Team":"API","MaxReviews":2}}`, 200)
	call(owner, owner.csrf, `{"Action":"member","Member":{"Login":"stranger","Name":"Other user","Team":"UI","Note":"not public"}}`, 200)
	const enable = `{"Action":"auto_assign","Enabled":true}`
	call(owner, "", enable, 403)
	call(owner, "bad", enable, 403)
	call(lead, lead.csrf, enable, 404)
	call(dev, dev.csrf, enable, 404)
	call(owner, owner.csrf, `{"Action":"auto_assign"}`, 400)
	if data := call(owner, owner.csrf, `{"View":"list"}`, 200); !strings.Contains(data, `"AutoAssign":false`) {
		t.Fatal("unexpected auto assignment")
	}
	if resp, html := dev.get("/"); resp.StatusCode != 200 || !strings.Contains(html, `href="`+path+`"`) || strings.Contains(html, e.repo) {
		t.Fatal("invited user should only see the review link")
	}
	if resp, body := dev.get(path); resp.StatusCode != 200 || !strings.Contains(body, "reviews.js") {
		t.Fatal("missing invited user's page")
	}
	if resp, _ := dev.get(fmt.Sprintf("/api/projects/%d/pulls", p.ID)); resp.StatusCode != 404 {
		t.Fatal("access to owner graph")
	}
	call(lead, lead.csrf, `{"Action":"member","Member":{"Login":"stranger","Name":"Other","Status":"away"}}`, 400)
	call(lead, lead.csrf, `{"Action":"hide","IID":4}`, 404)
	call(owner, owner.csrf, `{"Action":"hide","IID":4}`, 200)
	if data := call(lead, lead.csrf, `{"Tab":"hidden","View":"list"}`, 200); strings.Contains(data, "Scoped PR") {
		t.Fatal("hidden PR leaked")
	}
	call(owner, owner.csrf, `{"Action":"restore","IID":4}`, 200)
	call(lead, lead.csrf, `{"Action":"assign","IID":4,"Login":"stranger"}`, 404)
	call(dev, dev.csrf, `{"Action":"assign","IID":4,"Login":"alex"}`, 404)
	call(lead, lead.csrf, `{"Action":"member","Member":{"Login":"alex","Name":"Replace","Team":"UI","Role":"developer","MaxReviews":96}}`, 200)
	data := call(lead, lead.csrf, `{"IID":4}`, 200)
	for _, private := range []string{"stranger", "not public", "Replace", e.repo, "dev-test"} {
		if strings.Contains(data, private) {
			t.Fatal("other team, local source or profile leaked", private)
		}
	}
	if !strings.Contains(data, `"MaxReviews":2`) {
		t.Fatal("manager modified limit")
	}
	call(lead, lead.csrf, `{"Action":"assign","IID":4,"Login":"alex"}`, 200)
	call(lead, lead.csrf, `{"Action":"extend","Cycle":1,"IID":4,"Login":"alex"}`, 404)
	call(dev, dev.csrf, `{"Action":"deadline","Cycle":1,"IID":4,"Login":"alex"}`, 404)
	call(dev, dev.csrf, `{"Action":"link","Login":"lead"}`, 404)
	link := call(dev, dev.csrf, `{"Action":"link","Login":"alex"}`, 200)
	if !strings.Contains(link, "https://t.me/teampulse_test?start=") {
		t.Fatal("private binding link")
	}
	data = call(dev, dev.csrf, `{"Tab":"active","IID":4}`, 200)
	var page struct {
		Rows []struct {
			Cycles []struct {
				Due       time.Time
				CanExtend bool
			}
		}
		People map[string]any
	}
	if err = json.Unmarshal([]byte(data), &page); err != nil || len(page.Rows) != 1 || len(page.Rows[0].Cycles) != 1 || len(page.People) != 1 || !page.Rows[0].Cycles[0].CanExtend {
		t.Fatal("personal view", err)
	}
	if strings.Contains(data, "start=") || strings.Contains(data, "TGUser") || strings.Contains(data, "Token") {
		t.Fatal("link or Telegram credentials exposed")
	}
	body := fmt.Sprintf(`{"Action":"extend","Cycle":1,"IID":4,"Login":"alex","Expected":%q}`, page.Rows[0].Cycles[0].Due.Format(time.RFC3339Nano))
	call(dev, dev.csrf, body, 200)
	call(dev, dev.csrf, body, 400)
	call(lead, lead.csrf, `{"Action":"cancel","Cycle":1,"IID":4,"Login":"alex"}`, 200)
	call(owner, owner.csrf, `{"Action":"member","Member":{"Login":"alex","Name":"Alex","User":"dev-test","Status":"fired"}}`, 200)
	call(dev, dev.csrf, "{}", 404)
	if _, html := dev.get("/"); strings.Contains(html, `href="`+path+`"`) {
		t.Fatal("removed member still sees project")
	}
	call(owner, owner.csrf, enable, 200)
	if data := call(owner, owner.csrf, `{"View":"list"}`, 200); !strings.Contains(data, `"AutoAssign":true`) {
		t.Fatal("auto assignment not persisted")
	}
	call(owner, owner.csrf, `{"Action":"auto_assign","Enabled":false}`, 200)
}
