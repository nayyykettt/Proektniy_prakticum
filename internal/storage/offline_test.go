package storage

import (
	"errors"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestOfflineStableReadAndLimits(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	project := domain.Project{Name: "demo", RepoURL: "repo"}
	if err := s.CreateProject(ctx, &project); err != nil {
		t.Fatal(err)
	}
	from := time.Now().UTC().Truncate(time.Second)
	p := domain.Period{From: from, To: from.Add(time.Hour)}
	err := s.StableRead(ctx, func() error {
		return s.SaveCommits(ctx, project.ID, []domain.Commit{
			{SHA: "earlier", AuthoredAt: from.Add(-time.Second)},
			{SHA: "included", AuthoredAt: from, Files: []domain.FileChange{{Path: "README.md"}, {Path: "README.txt"}}},
			{SHA: "later", AuthoredAt: p.To},
		})
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("concurrent update must discard inconsistent snapshot: %v", err)
	}
	for _, tc := range []struct {
		commits, files int
		fits           bool
	}{{1, 2, true}, {0, 2, false}, {1, 1, false}} {
		ok, err := s.FitsOfflineWindow(ctx, project.ID, p, tc.commits, tc.files)
		if err != nil || ok != tc.fits {
			t.Fatalf("window %+v: %t, %v", tc, ok, err)
		}
	}
}
