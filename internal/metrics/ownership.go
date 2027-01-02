package metrics

import (
	"sort"

	"teampulse/internal/domain"
)

// computeOwnership определяет владельца каждого «живого» файла (автор с наибольшим
// числом изменённых строк) и bus factor — минимальное число людей, владеющих > 50% файлов.
func computeOwnership(ds *domain.Dataset, p domain.Period, f Filter, opt Options, s *Snapshot) map[int64]int {
	since := p.To.Add(-opt.OwnershipWindow)
	alive := map[string]bool{}
	lines := map[string]map[int64]int{}
	for _, c := range ds.Commits {
		if c.IsMerge || !c.AuthoredAt.Before(p.To) || !f.has(c.AuthorID) {
			continue
		}
		for _, fc := range c.Files {
			if fc.Excluded {
				continue
			}
			if lines[fc.Path] == nil {
				lines[fc.Path] = map[int64]int{}
			}
			lines[fc.Path][c.AuthorID] += fc.Additions + fc.Deletions
			if !c.AuthoredAt.Before(since) {
				alive[fc.Path] = true
			}
		}
	}
	// Для живых путей учитываем и более ранний вклад, агрегированный в SQLite.
	for _, old := range ds.EarlierChanges {
		if alive[old.Path] && f.has(old.AuthorID) && !IsBot(ds.Authors[old.AuthorID]) {
			lines[old.Path][old.AuthorID] += old.Lines
		}
	}
	owned := map[int64]int{}
	for path := range alive {
		var owner int64
		best := -1
		for aid, n := range lines[path] {
			if n > best || (n == best && aid < owner) {
				owner, best = aid, n
			}
		}
		owned[owner]++
	}
	total := len(alive)
	s.Summary.FilesTracked = total
	for aid, n := range owned {
		s.Ownership = append(s.Ownership, OwnerShare{AuthorID: aid, Name: ds.Authors[aid].Name, Files: n, Share: pct(n, total)})
	}
	sort.Slice(s.Ownership, func(i, j int) bool {
		if s.Ownership[i].Files != s.Ownership[j].Files {
			return s.Ownership[i].Files > s.Ownership[j].Files
		}
		return s.Ownership[i].AuthorID < s.Ownership[j].AuthorID
	})
	covered := 0
	for _, o := range s.Ownership {
		if total == 0 || covered*2 > total {
			break
		}
		covered += o.Files
		s.Summary.BusFactor++
	}
	return owned
}
