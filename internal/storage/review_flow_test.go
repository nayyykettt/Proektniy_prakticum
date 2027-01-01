package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"teampulse/internal/domain"
)

// Start from versions with real PR data. Installing the
// review scheduler must not discard the old cache, audit, jobs or deliveries.
func TestReviewFlowMigration(t *testing.T) {
	for _, version := range []int{13, 14, 16} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "reviews.db")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := db.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY)")
			for i := 1; i <= version; i++ {
				files, err := fs.Glob(migrations, fmt.Sprintf("migrations/%03d_*.sql", i))
				if err != nil || len(files) != 1 {
					t.Fatal(i, files, err)
				}
				sql, err := migrations.ReadFile(files[0])
				if err != nil {
					t.Fatal(err)
				}
				exec(string(sql))
				exec("INSERT INTO schema_migrations VALUES(?)", i)
			}
			exec("INSERT INTO projects(id,name,repo_url,created_at) VALUES(7,'old','local',1)")
			exec(`INSERT INTO pull_cache VALUES(7,4,33,'{"iid":4,"title":"old PR"}')`)
			exec(`INSERT INTO pull_settings(project_id,cache) VALUES(7,'{"GitHub":true}')`)
			exec(`INSERT INTO pull_assignments(project_id,iid,entry) VALUES(7,4,'{"IID":4,"Actor":"original","After":["alex"]}')`)
			if version >= 14 {
				exec(`INSERT INTO review_flow(project_id,version,payload) VALUES(7,9,'{"Jobs":[{"Kind":"assign"}]}')`)
				exec(`INSERT INTO review_hooks(project_id,delivery,iid,received) VALUES(7,'test',4,1)`)
				exec("INSERT INTO review_bot VALUES(1,893)")
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			s, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			pr, audit, _, meta, err := s.Pulls(ctx, 7)
			if err != nil || len(pr) != 1 || pr[0].Title != "old PR" || len(audit) != 1 || audit[0].Actor != "original" || !meta.GitHub {
				t.Fatal("cache/audit", err)
			}
			due, gen, err := s.ReviewDue(ctx, 7)
			if err != nil || !due || gen == 0 {
				t.Fatal(due, gen, err)
			}
			if version >= 14 {
				var state struct {
					AutoAssign bool
					Jobs       []struct{ Kind string }
				}
				v, err := s.ReadFlow(ctx, 7, &state, false)
				if err != nil || state.AutoAssign || v != 9 || len(state.Jobs) != 1 || state.Jobs[0].Kind != "assign" {
					t.Fatal("state", err)
				}
				if cursor, err := s.BotCursor(ctx); err != nil || cursor != 893 {
					t.Fatal(cursor, err)
				}
				if n, iid, err := s.PendingHook(ctx, 7); err != nil || n == 0 || iid != 4 {
					t.Fatal(n, iid, err)
				}
			}
		})
	}
}

func TestReviewWriteLeaseAndHookRetry(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "reviews.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := domain.Project{Name: "review lease", RepoURL: "local"}
	if err = s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	other, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	state := map[string]any{}
	v, err := s.ReadFlow(ctx, p.ID, &state, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = other.ReadFlow(ctx, p.ID, &state, true); !errors.Is(err, domain.ErrSyncActive) {
		t.Fatal("concurrent lease", err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE review_flow SET lease_until=0 WHERE project_id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	next, err := other.ReadFlow(ctx, p.ID, &state, true)
	if err != nil || next <= v {
		t.Fatal(next, err)
	}
	defer other.ReleaseFlow(p.ID, next)
	s.ReleaseFlow(p.ID, v)
	if err = s.SaveFlow(ctx, p.ID, v, state, nil); !errors.Is(err, domain.ErrSyncActive) {
		t.Fatal("stale writer", err)
	}
	if err = other.StageReview(ctx, p.ID, next, state, 4); err != nil {
		t.Fatal(err)
	}
	for i, iid := range []int{4, 5, 5} {
		if err = s.Hook(ctx, p.ID, fmt.Sprint(i), iid); err != nil {
			t.Fatal(err)
		}
	}
	n, iid, err := s.PendingHook(ctx, p.ID)
	if err != nil || n != 2 || iid != 4 {
		t.Fatal(n, iid, err)
	}
	if err = s.RetryHooks(ctx, p.ID, n, iid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	n, iid, err = s.PendingHook(ctx, p.ID)
	if err != nil || n != 4 || iid != 5 {
		t.Fatal("unrelated PR was delayed", n, iid, err)
	}
	if err = s.Hook(ctx, p.ID, "later", 5); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishHooks(ctx, p.ID, n, iid); err != nil {
		t.Fatal(err)
	}
	n, iid, err = s.PendingHook(ctx, p.ID)
	if err != nil || n != 5 || iid != 5 {
		t.Fatal("lost new delivery", n, iid, err)
	}
}
