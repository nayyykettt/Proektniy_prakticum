package app

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"teampulse/internal/config"
	"teampulse/internal/domain"
	"teampulse/internal/provider"
	"teampulse/internal/secure"
	"teampulse/internal/storage"
	"teampulse/internal/testutil"
	"teampulse/internal/zerocracy"
)

func recoveryApp(t *testing.T, dir string) *App {
	t.Helper()
	cfg := &config.Config{DataDir: dir, DBPath: filepath.Join(dir, "test.sqlite"), AllowLocalRepos: true, CloneTimeout: time.Minute, MaxCommits: 100}
	store, err := storage.Open(t.Context(), cfg.DBPath)
	requireOK(t, err)
	t.Cleanup(func() { store.Close() })
	box, err := secure.NewBox([]byte("recovery-test-secret"))
	requireOK(t, err)
	a := New(cfg, store, box, zerocracy.DefaultPolicy(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.NewProvider = func(domain.Project, string) (provider.Provider, error) { return &fakeProvider{}, nil }
	return a
}

func recoveryProject(t *testing.T, a *App) domain.Project {
	t.Helper()
	r := testutil.NewRepo(t)
	for i := range 2 {
		r.Commit(testutil.FakeCommit{Author: "A", Email: "a@example.org", When: time.Now().Add(time.Duration(i-3) * time.Hour), Message: "change", Files: map[string]string{"a.go": strings.Repeat("line\n", i+1)}})
	}
	p := domain.Project{Name: "restart", RepoURL: r.Dir, Provider: domain.ProviderT1Code}
	requireOK(t, a.Store.CreateProject(t.Context(), &p))
	return p
}

func TestResumeAfterProcessExit(t *testing.T) {
	if dir := os.Getenv("TP_TEST_CRASH_DIR"); dir != "" {
		a := recoveryApp(t, dir)
		a.NewProvider = func(domain.Project, string) (provider.Provider, error) {
			// Terminate after Git commits, before the provider and final state.
			os.Exit(73)
			return nil, nil
		}
		_, err := a.Sync(t.Context(), 1)
		t.Fatalf("missed crash point: %v", err)
	}
	dir := t.TempDir()
	a := recoveryApp(t, dir)
	p := recoveryProject(t, a)
	requireOK(t, a.Store.Close())
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestResumeAfterProcessExit$")
	cmd.Env = append(os.Environ(), "TP_TEST_CRASH_DIR="+dir)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 73 {
		t.Fatalf("%v %s", err, out)
	}
	a = recoveryApp(t, dir)
	before, err := a.Store.GetProject(t.Context(), p.ID)
	requireOK(t, err)
	if before.SyncStatus != domain.SyncRunning || before.LastSyncedSHA != "" {
		t.Fatal(before.SyncStatus)
	}
	requireOK(t, a.StartSyncs(t.Context()))
	a.Wait()
	checkRecovered(t, a, p.ID)
}

func checkRecovered(t *testing.T, a *App, id int64) {
	t.Helper()
	p, err := a.Store.GetProject(t.Context(), id)
	requireOK(t, err)
	if p.SyncStatus != domain.SyncOK || p.LastSyncedSHA == "" || a.IsRunning(id) {
		t.Fatalf("status=%s %s", p.SyncStatus, p.SyncError)
	}
	db, err := sql.Open("sqlite", a.Cfg.DBPath)
	requireOK(t, err)
	defer db.Close()
	for _, table := range []string{"commits", "file_changes"} {
		var count int
		requireOK(t, db.QueryRow("SELECT count(*) FROM "+table+" WHERE project_id=?", id).Scan(&count))
		if count != 2 {
			t.Fatalf("%s: %d", table, count)
		}
	}
}

func TestSyncStateWriteFailure(t *testing.T) {
	a := recoveryApp(t, t.TempDir())
	p := recoveryProject(t, a)
	db, err := sql.Open("sqlite", a.Cfg.DBPath)
	requireOK(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER deny BEFORE UPDATE OF sync_status ON projects WHEN NEW.sync_status='ok' BEGIN SELECT RAISE(ABORT,'final denied'); END`)
	requireOK(t, err)
	res, err := a.Sync(t.Context(), p.ID)
	if err == nil || !strings.Contains(err.Error(), "final denied") || res.Status != domain.SyncFailed || a.IsRunning(p.ID) {
		t.Fatal(res, err)
	}
	_, err = db.Exec("DROP TRIGGER deny")
	requireOK(t, err)
	requireOK(t, a.StartSyncs(t.Context()))
	a.Wait()
	checkRecovered(t, a, p.ID)
	_, err = db.Exec(`CREATE TRIGGER deny BEFORE UPDATE OF sync_status ON projects BEGIN SELECT RAISE(ABORT,'start denied'); END`)
	requireOK(t, err)
	if err := a.SyncAsync(p.ID); err == nil || a.IsRunning(p.ID) {
		t.Fatal("accepted despite failed write")
	}
	requireOK(t, a.Store.Close())
	if err := a.SyncAsync(p.ID); err == nil || a.IsRunning(p.ID) {
		t.Fatal("accepted with closed DB")
	}
}

func TestQueuedSyncShutdown(t *testing.T) {
	dir := t.TempDir()
	a := recoveryApp(t, dir)
	p := recoveryProject(t, a)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	requireOK(t, a.StartSyncs(ctx))
	for range cap(a.imports) {
		requireOK(t, a.enterImport(ctx))
	}
	requireOK(t, a.SyncAsync(p.ID))
	if _, err := a.Sync(ctx, p.ID); !errors.Is(err, domain.ErrSyncActive) {
		t.Fatal(err)
	}
	if err := a.RefreshPulls(ctx, p.ID); !errors.Is(err, domain.ErrSyncActive) {
		t.Fatal(err)
	}
	cancel()
	a.Wait()
	requireOK(t, a.Store.Close())
	a = recoveryApp(t, dir)
	requireOK(t, a.StartSyncs(t.Context()))
	a.Wait()
	checkRecovered(t, a, p.ID)
}

func TestConcurrentProjectImports(t *testing.T) {
	a := recoveryApp(t, t.TempDir())
	p := recoveryProject(t, a)
	projects := []int64{p.ID}
	for _, name := range []string{"second", "third"} {
		q := domain.Project{Name: name, RepoURL: p.RepoURL}
		requireOK(t, a.Store.CreateProject(t.Context(), &q))
		projects = append(projects, q.ID)
	}
	for _, id := range projects {
		requireOK(t, a.SyncAsync(id))
	}
	a.Wait()
	for _, id := range projects {
		p, err := a.Store.GetProject(t.Context(), id)
		requireOK(t, err)
		idx, err := a.Store.SyncIndex(t.Context(), id)
		requireOK(t, err)
		if p.SyncStatus != domain.SyncOK || len(idx) != 2 {
			t.Fatalf("project %d status %s: %s", id, p.SyncStatus, p.SyncError)
		}
	}
}

type incompleteGitHubSync struct {
	provider.GitHubReviews
	incomplete  bool
	issuesReads int
}

func (g *incompleteGitHubSync) Pulls(_ context.Context, _ []*domain.Pull, m *domain.PullCache) ([]*domain.Pull, error) {
	m.Updated = time.Now().UTC()
	if g.incomplete {
		return nil, provider.ErrPartialPulls
	}
	return nil, nil
}
func (g *incompleteGitHubSync) RetryAt() time.Time { return time.Time{} }
func (g *incompleteGitHubSync) FetchGitHubIssues(_ context.Context, _ time.Time) ([]domain.Issue, error) {
	g.issuesReads++
	return []domain.Issue{{IID: 1, Title: "check", State: "opened", CreatedAt: time.Now().UTC()}}, nil
}

func TestFullImportReportsPartialPullsAndStillSavesIssues(t *testing.T) {
	a := recoveryApp(t, t.TempDir())
	p := domain.Project{Name: "partial", RepoURL: "https://github.com/example/project"}
	ctx := t.Context()
	requireOK(t, a.Store.CreateProject(ctx, &p))
	fake := &incompleteGitHubSync{incomplete: true}
	a.NewGitHub = func(string, string) provider.GitHubReviews { return fake }
	var res SyncResult
	if err := a.syncProvider(ctx, p, &res); !errors.Is(err, provider.ErrPartialPulls) {
		t.Fatalf("did not propagate partial PRs to full sync: %v", err)
	}
	meta, err := a.Store.PullMeta(ctx, p.ID)
	requireOK(t, err)
	if res.Issues != 1 || fake.issuesReads != 1 || meta.GitHubIssuesSyncedAt.IsZero() || meta.Warning == "" {
		t.Fatalf("lost independent progress: issues=%d reads=%d meta=%+v", res.Issues, fake.issuesReads, meta)
	}
	// The manual refresh keeps its progress indication in PullMeta.Warning.
	requireOK(t, a.RefreshPulls(ctx, p.ID))
	fake.incomplete = false
	requireOK(t, a.syncProvider(ctx, p, &res))
	meta, err = a.Store.PullMeta(ctx, p.ID)
	requireOK(t, err)
	if meta.Warning != "" {
		t.Fatal("stale warning", meta.Warning)
	}
}
