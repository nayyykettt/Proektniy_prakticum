package storage

import (
	"errors"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func TestAuthorConfirmationAndTeamHistory(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	p := &domain.Project{Name: "history", RepoURL: "repo"}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	cs := []domain.Commit{{SHA: "a", AuthorName: "Same", AuthorEmail: "a@test.invalid"}, {SHA: "b", AuthorName: "Same", AuthorEmail: "b@test.invalid"}, {SHA: "bot", AuthorName: "automation[bot]", AuthorEmail: "bot@test.invalid"}}
	if err := s.SaveCommits(ctx, p.ID, cs); err != nil {
		t.Fatal(err)
	}
	a, b, bot := cs[0].AuthorID, cs[1].AuthorID, cs[2].AuthorID
	if a == b {
		t.Fatal("same name is not identity evidence")
	}
	as, err := s.ListAuthors(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, au := range as {
		if au.Verified {
			t.Fatalf("raw Git identity classified as verified: %+v", au)
		}
	}
	if err := s.SetAuthorVerified(ctx, p.ID, a, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAuthorVerified(ctx, p.ID, bot, true); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("bot approved: %v", err)
	}
	if err := s.SetAuthorVerified(ctx, p.ID+1, a, true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("scope check: %v", err)
	}
	team := &domain.Team{ProjectID: p.ID, Name: "A", MemberIDs: []int64{a}}
	if err := s.SaveTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	members, err := s.TeamMemberships(ctx, p.ID, team.ID)
	if err != nil || len(members) != 1 {
		t.Fatalf("membership: %+v %v", members, err)
	}
	first := members[0].From
	if members[0].Contains(first.Add(-time.Second)) {
		t.Fatal("fabricated pre-observation membership")
	}
	team.Name = "Renamed"
	if err := s.SaveTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	members, err = s.TeamMemberships(ctx, p.ID, team.ID)
	if err != nil || len(members) != 1 || !members[0].From.Equal(first) {
		t.Fatalf("rename reset membership: %+v %v", members, err)
	}
	// Advance the observed start in the disposable test DB to avoid a sleep;
	// simulate a previous interval, not data from an actual team.
	past := first.Add(-time.Hour)
	if _, err := s.db.ExecContext(ctx, `UPDATE team_membership_history SET from_ts=? WHERE team_id=?`, past.Unix(), team.ID); err != nil {
		t.Fatal(err)
	}
	team.MemberIDs = []int64{b}
	if err := s.SaveTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	members, err = s.TeamMemberships(ctx, p.ID, team.ID)
	if err != nil || len(members) != 2 {
		t.Fatalf("change: %+v %v", members, err)
	}
	if members[0].AuthorID != a || members[0].To == nil || !members[0].Contains(past) || members[0].Contains(*members[0].To) || members[1].AuthorID != b || members[1].Contains(past) {
		t.Fatalf("historical boundary: %+v", members)
	}
	if err := s.MergeAuthors(ctx, p.ID, a, b); err != nil {
		t.Fatal(err)
	}
	members, err = s.TeamMemberships(ctx, p.ID, team.ID)
	if err != nil {
		t.Fatal(err)
	}
	view := (&domain.Dataset{}).ForMemberships(members)
	if !view.MemberAt(a, past) {
		t.Fatal("old interval removed by alias merge")
	}
	found := false
	for _, m := range members {
		if m.AuthorID == b && m.To != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("retired author history removed: %+v", members)
	}
	got, err := s.GetTeam(ctx, p.ID, team.ID)
	if err != nil || len(got.MemberIDs) != 1 || got.MemberIDs[0] != a {
		t.Fatalf("canonical roster: %+v %v", got, err)
	}
	if err := s.SetAuthorVerified(ctx, p.ID, a, false); err != nil {
		t.Fatal(err)
	}
	as, err = s.ListAuthors(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, au := range as {
		if au.ID == a && au.Verified {
			t.Fatal("revocation failed")
		}
	}
}

func TestAuthoritativeProviderBotCannotBeConfirmed(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	p := &domain.Project{Name: "bot-provenance", RepoURL: "repo"}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	// The authenticated provider classifies this identity; no login keywords.
	if err := s.SaveMergeRequests(ctx, p.ID, []domain.MergeRequest{{IID: 1, Title: "CI", AuthorName: "Service", AuthorLogin: "service-account", ProviderBot: true}}); err != nil {
		t.Fatal(err)
	}
	as, err := s.ListAuthors(ctx, p.ID)
	if err != nil || len(as) != 1 {
		t.Fatalf("authors: %+v %v", as, err)
	}
	if as[0].Verified || as[0].VerificationSource != "provider_bot" {
		t.Fatalf("bot classification: %+v", as)
	}
	if err := s.SetAuthorVerified(ctx, p.ID, as[0].ID, true); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("provider bot approved: %v", err)
	}
	if err := s.SetAuthorVerified(ctx, p.ID, as[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAuthorVerified(ctx, p.ID, as[0].ID, true); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("revocation lost bot proof: %v", err)
	}
}

func TestLastTeamCommitDatesIncludesStartExcludesEnd(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	p := &domain.Project{Name: "last-team-commit", RepoURL: "repo"}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 4, 2, 23, 59, 59, 0, time.UTC)
	to := from.Add(time.Second)
	cs := []domain.Commit{
		{SHA: "before", AuthorName: "A", AuthorEmail: "a@test.invalid", AuthoredAt: from.Add(-time.Second)},
		{SHA: "start", AuthorName: "A", AuthorEmail: "a@test.invalid", AuthoredAt: from},
		{SHA: "end", AuthorName: "A", AuthorEmail: "a@test.invalid", AuthoredAt: to},
		{SHA: "after", AuthorName: "A", AuthorEmail: "a@test.invalid", AuthoredAt: to.Add(time.Hour)},
		{SHA: "team-b", AuthorName: "B", AuthorEmail: "b@test.invalid", AuthoredAt: to},
		{SHA: "merge", AuthorName: "B", AuthorEmail: "b@test.invalid", AuthoredAt: to.Add(time.Hour), IsMerge: true},
	}
	if err := s.SaveCommits(ctx, p.ID, cs); err != nil {
		t.Fatal(err)
	}
	team := &domain.Team{ProjectID: p.ID, Name: "A", MemberIDs: []int64{cs[0].AuthorID, cs[4].AuthorID}}
	if err := s.SaveTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	// A test fixture represents observed, not extrapolated, memberships.
	if _, err := s.db.ExecContext(ctx, `UPDATE team_membership_history SET from_ts=?,to_ts=? WHERE team_id=? AND author_id=?`, from.Unix(), to.Unix(), team.ID, cs[0].AuthorID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE team_membership_history SET from_ts=? WHERE team_id=? AND author_id=?`, to.Unix(), team.ID, cs[4].AuthorID); err != nil {
		t.Fatal(err)
	}
	got, err := s.LastTeamCommitDates(ctx, p.ID, team.ID)
	if err != nil || len(got) != 2 || !got[cs[0].AuthorID].Equal(from) || !got[cs[4].AuthorID].Equal(to) {
		t.Fatalf("half-open historical commit selection: %+v %v", got, err)
	}
	other, err := s.LastTeamCommitDates(ctx, p.ID+1, team.ID)
	if err != nil || len(other) != 0 {
		t.Fatalf("project isolated: %+v %v", other, err)
	}
}
