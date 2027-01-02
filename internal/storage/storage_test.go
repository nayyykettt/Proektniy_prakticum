package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"teampulse/internal/domain"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestUserCommitWeeks(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	for _, login := range []string{"alice", "bob"} {
		user, err := s.CreateUser(ctx, login, "hash")
		if err != nil {
			t.Fatal(err)
		}
		p := domain.Project{Name: "demo", OwnerID: user.ID, RepoURL: "repo"}
		if err := s.CreateProject(ctx, &p); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveCommits(ctx, p.ID, []domain.Commit{
			{SHA: "early", AuthoredAt: start.Add(-time.Second)},
			{SHA: "start", AuthoredAt: start},
			{SHA: "merge", AuthoredAt: start, IsMerge: true},
			{SHA: "second", AuthoredAt: start.AddDate(0, 0, 7)},
			{SHA: "last", AuthoredAt: start.AddDate(0, 0, 14).Add(-time.Second)},
			{SHA: "late", AuthoredAt: start.AddDate(0, 0, 14)},
		}); err != nil {
			t.Fatal(err)
		}
		got, err := s.UserCommitWeeks(ctx, user.ID, start, 2)
		if err != nil {
			t.Fatal(err)
		}
		if counts := got[p.ID]; len(got) != 1 || len(counts) != 2 || counts[0] != 1 || counts[1] != 2 {
			t.Fatalf("история коммитов %s: %v", login, got)
		}
	}
}

func TestProjectCRUD(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	p := &domain.Project{Name: "demo", RepoURL: "https://example.com/r.git", Provider: domain.ProviderNone, TokenEnc: []byte{1, 2}}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(ctx, &domain.Project{Name: "demo", RepoURL: "x"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("ожидался конфликт, got %v", err)
	}
	got, err := s.GetProject(ctx, p.ID)
	if err != nil || got.Name != "demo" || !got.HasToken || got.SyncStatus != domain.SyncNever {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := s.DeleteProject(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetProject(ctx, p.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ожидалось ErrNotFound, got %v", err)
	}
}

func TestImportedProjectKeepsSource(t *testing.T) {
	ctx := context.Background()
	for _, activity := range []string{"commit", "mr", "issue", "sha"} {
		t.Run(activity, func(t *testing.T) {
			s := newStore(t)
			p := domain.Project{Name: "source", RepoURL: "repo-a", Branch: "main", Provider: domain.ProviderT1Code,
				ProviderURL: "https://code.example", ProviderProjectID: "1"}
			if err := s.CreateProject(ctx, &p); err != nil {
				t.Fatal(err)
			}
			// p прочитан до импорта: защита должна сработать и для устаревшей копии.
			var err error
			switch activity {
			case "commit":
				err = s.SaveCommits(ctx, p.ID, []domain.Commit{{SHA: "a", AuthorName: "A", AuthoredAt: time.Now()}})
			case "mr":
				err = s.SaveMergeRequests(ctx, p.ID, []domain.MergeRequest{{IID: 1, AuthorName: "A", CreatedAt: time.Now()}})
			case "issue":
				err = s.SaveIssues(ctx, p.ID, []domain.Issue{{IID: 1, CreatedAt: time.Now()}})
			case "sha":
				err = s.SetSyncState(ctx, p.ID, domain.SyncFailed, "", "a")
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"url", "branch", "provider", "instance", "project"} {
				changed := p
				switch field {
				case "url":
					changed.RepoURL = "repo-b"
				case "branch":
					changed.Branch = "other"
				case "provider":
					changed.Provider = domain.ProviderNone
				case "instance":
					changed.ProviderURL = "https://other.example"
				case "project":
					changed.ProviderProjectID = "2"
				}
				if err := s.UpdateProject(ctx, &changed); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("%s: %v", field, err)
				}
			}
			p.Name, p.TokenEnc = "renamed", []byte("new token")
			if err := s.UpdateProject(ctx, &p); err != nil {
				t.Fatal(err)
			}
			got, err := s.GetProject(ctx, p.ID)
			if err != nil || !got.SourceLocked || got.RepoURL != "repo-a" || got.Name != "renamed" {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestAuthorIdentityRequiresExplicitGitProviderLink(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	p := &domain.Project{Name: "p", RepoURL: "x", Provider: domain.ProviderT1Code}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	commits := []domain.Commit{
		{SHA: "a1", AuthorName: "Иван Петров", AuthorEmail: "Ivan@Corp.ru", AuthoredAt: at,
			Files: []domain.FileChange{{Path: "main.go", Additions: 10}}},
		{SHA: "a2", AuthorName: "Иван Петров", AuthorEmail: "ivan@corp.ru", AuthoredAt: at.Add(time.Hour)},
	}
	if err := s.SaveCommits(ctx, p.ID, commits); err != nil {
		t.Fatal(err)
	}
	// Повторная загрузка тех же коммитов не создаёт дублей.
	if err := s.SaveCommits(ctx, p.ID, commits); err != nil {
		t.Fatal(err)
	}
	mr := domain.MergeRequest{IID: 1, Title: "feat", AuthorLogin: "ipetrov", AuthorName: "Иван Петров", State: "merged",
		CreatedAt: at, Additions: 5, Deletions: 1,
		Reviews: []domain.Review{{AuthorLogin: "anna", AuthorName: "Анна", At: at.Add(time.Hour), Comments: 2}}}
	if err := s.SaveMergeRequests(ctx, p.ID, []domain.MergeRequest{mr}); err != nil {
		t.Fatal(err)
	}
	authors, _ := s.ListAuthors(ctx, p.ID)
	if len(authors) != 3 {
		t.Fatalf("провайдер и Git не должны склеиваться по имени: %+v", authors)
	}
	ds, err := s.LoadDataset(ctx, p.ID, at.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Commits) != 2 || len(ds.Commits[0].Files) != 1 {
		t.Fatalf("commits: %+v", ds.Commits)
	}
	gitID, providerID := ds.Commits[0].AuthorID, ds.MergeRequests[0].AuthorID
	if gitID == providerID || ds.Authors[gitID].Verified || !ds.Authors[providerID].Verified {
		t.Fatalf("непроверенный Git и учётная запись провайдера: %+v", ds.Authors)
	}
	if len(ds.MergeRequests[0].Reviews) != 1 {
		t.Fatal("ревью не сохранено")
	}

	// Explicitly confirmed merge, not a name-based guess.
	if err := s.MergeAuthors(ctx, p.ID, providerID, gitID); err != nil {
		t.Fatal(err)
	}
	ds, err = s.LoadDataset(ctx, p.ID, at.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Authors) != 2 || ds.Commits[0].AuthorID != providerID || ds.MergeRequests[0].AuthorID != providerID || !ds.Authors[providerID].Verified {
		t.Fatalf("подтверждённое объединение: %+v", ds.Authors)
	}
}

func TestTeamsAndReports(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	p := &domain.Project{Name: "p", RepoURL: "x"}
	_ = s.CreateProject(ctx, p)
	_ = s.SaveCommits(ctx, p.ID, []domain.Commit{{SHA: "a", AuthorName: "A", AuthorEmail: "a@x", AuthoredAt: time.Now()}})
	authors, _ := s.ListAuthors(ctx, p.ID)

	team := &domain.Team{ProjectID: p.ID, Name: "Backend", MemberIDs: []int64{authors[0].ID}}
	if err := s.SaveTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTeam(ctx, &domain.Team{ProjectID: p.ID, Name: "X", MemberIDs: []int64{9999}}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("чужой автор должен отклоняться, got %v", err)
	}
	got, err := s.GetTeam(ctx, p.ID, team.ID)
	if err != nil || len(got.MemberIDs) != 1 {
		t.Fatalf("team %+v %v", got, err)
	}

	r := &domain.StoredReport{ProjectID: p.ID, From: time.Now().Add(-time.Hour), To: time.Now(), Trigger: "manual", Payload: []byte(`{}`)}
	if err := s.SaveReport(ctx, r); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListReports(ctx, p.ID, 10)
	if len(list) != 1 || list[0].Payload != nil {
		t.Fatalf("list %+v", list)
	}
	full, err := s.GetReport(ctx, r.ID)
	if err != nil || string(full.Payload) != `{}` {
		t.Fatalf("report %+v %v", full, err)
	}
}

func TestSQLiteLiteralPathAndProjectName(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "team#& metrics.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var foreignKeys, trustedSchema int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("foreign_keys=%d, err=%v", foreignKeys, err)
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA trusted_schema").Scan(&trustedSchema); err != nil || trustedSchema != 0 {
		t.Fatalf("trusted_schema=%d, err=%v", trustedSchema, err)
	}
	const name = "O'Connor — SELECT; team"
	project := domain.Project{Name: name, RepoURL: "https://git.example.test/team"}
	if err := s.CreateProject(ctx, &project); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProject(ctx, project.ID)
	if err != nil || got.Name != name {
		t.Fatalf("project name=%q, err=%v", got.Name, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("SQLite did not use the literal filename: %v", err)
	}
}

func TestAmbiguousNamesAndManualAliases(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	p := domain.Project{Name: "team", RepoURL: "local"}
	if err := s.CreateProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	commits := []domain.Commit{{SHA: "a", AuthorName: "Иван", AuthorEmail: "a@example.org"}, {SHA: "b", AuthorName: "Иван", AuthorEmail: "b@example.org"}}
	if err := s.SaveCommits(ctx, p.ID, commits); err != nil {
		t.Fatal(err)
	}
	if commits[0].AuthorID == commits[1].AuthorID {
		t.Fatal("совпадение имени не доказывает совпадение адресов")
	}
	if err := s.SaveIssues(ctx, p.ID, []domain.Issue{{IID: 1, AssigneeName: "ИВАН", AssigneeLogin: "ivan"}}); err != nil {
		t.Fatal(err)
	}
	people, err := s.ListAuthors(ctx, p.ID)
	if err != nil || len(people) != 3 {
		t.Fatalf("неоднозначный логин: %+v %v", people, err)
	}
	if err := s.MergeAuthors(ctx, p.ID, commits[0].AuthorID, commits[1].AuthorID); err != nil {
		t.Fatal(err)
	}
	extra := []domain.Commit{{SHA: "new", AuthorName: "Другой псевдоним", AuthorEmail: "B@example.org"}}
	if err := s.SaveCommits(ctx, p.ID, extra); err != nil || extra[0].AuthorID != commits[0].AuthorID {
		t.Fatalf("ручное объединение потеряно: %+v %v", extra, err)
	}
}

func TestDeletedIDsStayRetired(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	var last [3]int64
	for range 2 {
		p := domain.Project{Name: "demo", RepoURL: "https://example.org/repo"}
		if err := s.CreateProject(ctx, &p); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveCommits(ctx, p.ID, []domain.Commit{{SHA: "abc", AuthorName: "Tester", AuthorEmail: "test@example.org", AuthoredAt: time.Now()}}); err != nil {
			t.Fatal(err)
		}
		authors, err := s.ListAuthors(ctx, p.ID)
		if err != nil || len(authors) != 1 {
			t.Fatalf("authors: %v", err)
		}
		r := domain.StoredReport{ProjectID: p.ID, Payload: []byte("{}")}
		if err := s.SaveReport(ctx, &r); err != nil {
			t.Fatal(err)
		}
		ids := [3]int64{p.ID, authors[0].ID, r.ID}
		for i, id := range ids {
			if id <= last[i] {
				t.Fatalf("reused IDs %v after %v", ids, last)
			}
		}
		last = ids
		if err := s.DeleteProject(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
	}
}
