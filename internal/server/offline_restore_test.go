package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"teampulse/internal/app"
	"teampulse/internal/storage"
	"teampulse/internal/zerocracy"
)

// The phone may retry an already-delivered assignment when the service is
// brought back from backup. A fresh login on the restored instance exercises
// the same HTTP endpoint as the PWA, not a direct edit of queue tables.
func TestOfflineReviewReplayAfterRestore(t *testing.T) {
	e, owner, id := offlineProject(t)
	offlinePullFixture(t, e, id)
	const operation = "d5bdbaec-21c3-47ed-89f0-184d27ec7681"
	body := `{"operation":"` + operation + `","head":"abc","before":[],"after":["reviewer"]}`
	path := fmt.Sprintf("/api/projects/%d/offline/9", id)
	send := func(u *user, data string, want int) {
		t.Helper()
		if r, _ := antiGamingJSON(t, u, http.MethodPut, path, data, true); r.StatusCode != want {
			t.Fatalf("offline assignment: got %d, want %d", r.StatusCode, want)
		}
	}
	send(owner, body, http.StatusNoContent)
	dir := t.TempDir()
	archive := filepath.Join(dir, "backup")
	target := filepath.Join(dir, "restored")
	if _, err := storage.Backup(t.Context(), e.app.Cfg.DBPath, archive, "fixture", e.app.Box); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Restore(t.Context(), archive, target, e.app.Box); err != nil {
		t.Fatal(err)
	}
	cfg := *e.app.Cfg
	cfg.DBPath = filepath.Join(target, "teampulse.db")
	st, err := storage.Open(t.Context(), cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := app.New(&cfg, st, e.app.Box, e.app.Policy, e.app.Log)
	h, err := New(a, NewAuth(a))
	if err != nil {
		t.Fatal(err)
	}
	after := &env{srv: httptest.NewServer(h), app: a}
	defer func() { after.srv.Close(); a.Wait() }()
	login := after.newUser(t)
	r, _ := login.post("/login", url.Values{"login": {"offline-owner"}, "password": {"owner-password"}})
	if r.StatusCode != http.StatusOK || login.csrf == "" {
		t.Fatal("restored owner could not sign in")
	}
	send(login, body, http.StatusNoContent)
	send(login, strings.Replace(body, `"reviewer"`, `"different"`, 1), http.StatusConflict)
	_, audit, _, _, err := st.Pulls(t.Context(), id)
	if err != nil || len(audit) != 1 || audit[0].Operation != operation || !slices.Equal(audit[0].After, []string{"reviewer"}) {
		t.Fatalf("restored assignment changed or duplicated: count=%d err=%v", len(audit), err)
	}
	resp, raw := login.get(fmt.Sprintf("/api/projects/%d/contribution?days=7", id))
	var score zerocracy.Contribution
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &score) != nil || score.Mode != "verified_results" || score.Total != 0 || len(score.Events) != 0 {
		t.Fatal("assignment or replay created result points")
	}
}
