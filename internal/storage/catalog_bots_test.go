package storage

import (
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestCatalogActivityExcludesBotsLikeReport(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	u, err := s.CreateUser(ctx, "catalog-test", "hash")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Project{Name: "demo", OwnerID: u.ID, RepoURL: "repo"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	commits := []domain.Commit{
		{SHA: "a", AuthoredAt: start, AuthorName: "Human", AuthorEmail: "human@test.invalid"},
		{SHA: "b", AuthoredAt: start, AuthorName: "renovate[bot]", AuthorEmail: "robot@test.invalid"},
		{SHA: "c", AuthoredAt: start, AuthorName: "Second", AuthorEmail: "second@test.invalid"},
		{SHA: "d", AuthoredAt: start, AuthorName: "Human", AuthorEmail: "human@test.invalid", IsMerge: true},
	}
	if err := s.SaveCommits(ctx, p.ID, commits); err != nil {
		t.Fatal(err)
	}
	got, err := s.UserCommitWeeks(ctx, u.ID, start, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[p.ID]) != 1 || got[p.ID][0] != 2 {
		t.Fatalf("catalog activity: %v", got)
	}
}
