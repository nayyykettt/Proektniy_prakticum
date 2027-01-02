package metrics

import (
	"fmt"
	"testing"

	"teampulse/internal/domain"
)

func TestIntegrityEvidenceIsContextOnly(t *testing.T) {
	ds := &domain.Dataset{Authors: map[int64]domain.Author{1: {ID: 1, Name: "A", Verified: true}, 2: {ID: 2, Name: "B"}}}
	for i := 0; i < 5; i++ {
		ds.Commits = append(ds.Commits, commit(fmt.Sprint(i), 2, at(0, i+1), "fix: change #21", file("a.go", 5, 5)))
	}
	ds.Commits = append(ds.Commits, ds.Commits[0])
	p := domain.Period{From: t0, To: at(7, 0)}
	s := Compute(ds, p, nil, DefaultOptions())
	counts := map[string]int{}
	for _, signal := range s.Integrity.Signals {
		counts[signal.Name] = signal.Count
	}
	if s.Summary.Commits != 5 || s.Integrity.Commits != 6 || s.Integrity.UnverifiedCommits != 5 || s.Integrity.UnverifiedAuthors != 1 ||
		counts["Повторные SHA"] != 1 || counts["Повторяющиеся ссылки на задачи"] != 4 ||
		counts["Серии мелких коммитов"] != 1 || counts["Сходные формы изменений"] != 4 {
		t.Fatalf("unexpected evidence: %+v", s.Integrity)
	}
}

func TestKnowledgeDoesNotRewardRepeatedPairedChurn(t *testing.T) {
	ds := &domain.Dataset{Authors: map[int64]domain.Author{1: {ID: 1, Name: "A"}, 2: {ID: 2, Name: "B"}},
		Commits: []domain.Commit{commit("initial", 1, at(0, 1), "feat: implement", file("a.go", 100, 0))}}
	for i := 1; i <= 20; i++ {
		ds.Commits = append(ds.Commits, commit(fmt.Sprint(i), 2, at(1, i), "refactor: change", file("a.go", 60, 60)))
	}
	p := domain.Period{From: t0, To: at(7, 0)}
	s := Compute(ds, p, nil, DefaultOptions())
	if len(s.Ownership) != 1 || s.Ownership[0].AuthorID != 1 || s.Summary.Commits != 21 {
		t.Fatalf("knowledge or raw activity changed unexpectedly: %+v", s)
	}
	if got := KnowledgeEvidence(file("a.go", 60, 60), "style: format"); got > 1 {
		t.Fatalf("style evidence=%d", got)
	}
	if got := KnowledgeEvidence(file("a.go", 0, 5), "fix: remove bug"); got != 5 {
		t.Fatalf("logical deletion evidence=%d", got)
	}
}

func TestKnowledgeAmbiguityAndDeletedPath(t *testing.T) {
	ds := &domain.Dataset{Authors: map[int64]domain.Author{1: {ID: 1, Name: "A"}, 2: {ID: 2, Name: "B"}},
		Commits: []domain.Commit{
			commit("1", 1, at(0, 0), "feat: implement", file("a.go", 50, 0), file("old.go", 20, 0)),
			commit("2", 2, at(1, 0), "feat: improve", file("a.go", 50, 0), domain.FileChange{Path: "old.go", Kind: "delete", Deletions: 20}),
		}}
	s := Compute(ds, domain.Period{From: t0, To: at(7, 0)}, nil, DefaultOptions())
	if s.Knowledge.Tracked != 1 || s.Knowledge.Multiple != 1 || s.Knowledge.Uncertain != 1 || s.Summary.BusFactor != 0 || len(s.Knowledge.Candidates) != 2 {
		t.Fatalf("ambiguity lost: %+v", s.Knowledge)
	}
}

func TestTestEvidenceMissingIsNotPassed(t *testing.T) {
	ds := &domain.Dataset{Delivery: domain.DeliveryData{ObservedAt: at(6, 0), Changes: []domain.ReleasedChange{
		{Ref: "a", ReleasedAt: at(0, 0)},
		{Ref: "b", ReleasedAt: at(0, 0), Evidence: &domain.ReleaseEvidence{Tests: "passed"}},
		{Ref: "c", ReleasedAt: at(0, 0), Evidence: &domain.ReleaseEvidence{Tests: "failed"}},
		{Ref: "d", ReleasedAt: at(0, 0), Evidence: &domain.ReleaseEvidence{Tests: "skipped"}},
	}}}
	s := Compute(ds, domain.Period{From: t0, To: at(7, 0)}, nil, DefaultOptions())
	e := s.TestEvidence
	if e.Released != 4 || e.Passed != 1 || e.Failed != 1 || e.Skipped != 1 || e.Unknown != 1 {
		t.Fatalf("%+v", e)
	}
}
