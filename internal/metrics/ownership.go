package metrics

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"teampulse/internal/domain"
)

// KnowledgeCoverage describes evidence of familiarity, not actual knowledge or code ownership.
type KnowledgeCoverage struct {
	Version    int                  `json:"version"`
	Tracked    int                  `json:"tracked"`
	Clear      int                  `json:"clear_primary"`
	Uncertain  int                  `json:"uncertain"`
	Multiple   int                  `json:"multiple_candidates"`
	Prior      int                  `json:"uses_aggregate_history"`
	Candidates []KnowledgeCandidate `json:"candidates,omitempty"`
}

// KnowledgeEvidence gives a bounded signal when only path and numstat are available.
// Paired additions/removals may be real replacements or formatting; their weight is limited.
// The message is not a trustworthy classification; explicit style/revert labels only suppress evidence.
// Whole-file deletion, pure renames and binary changes do not demonstrate present familiarity.
func KnowledgeEvidence(fc domain.FileChange, message string) int {
	if fc.Excluded || fc.Binary || fc.Kind == "delete" || fc.Additions < 0 || fc.Deletions < 0 {
		return 0
	}
	n := fc.Additions + fc.Deletions
	if n <= 0 {
		return 0
	}
	subject := strings.ToLower(strings.TrimSpace(strings.SplitN(message, "\n", 2)[0]))
	net := max(fc.Additions, fc.Deletions) - min(fc.Additions, fc.Deletions)
	weight := min(100, net+min(10, min(fc.Additions, fc.Deletions)))
	if strings.HasPrefix(subject, "revert") || strings.HasPrefix(subject, "style:") || strings.HasPrefix(subject, "style(") {
		// These operations remain visible as activity but cannot establish a primary candidate.
		weight = 0
	}
	return weight
}

type fileFamiliarity struct {
	active   bool
	last     time.Time
	deleted  bool
	prior    map[int64]int
	episodes map[int64]map[string]int
}

type KnowledgeCandidate struct {
	Name     string `json:"name"`
	Files    int    `json:"files"`
	AuthorID int64  `json:"author_id"`
}

func computeOwnership(ds *domain.Dataset, p domain.Period, f Filter, opt Options, s *Snapshot) map[int64]int {
	// Deduplicate evidence within a known merged PR or, for Git-only data, within an author-day.
	prForSHA := map[string]int{}
	for _, mr := range ds.MergeRequests {
		if mr.MergedAt == nil || !mr.MergedAt.Before(p.To) || mr.Details == nil {
			continue
		}
		for _, sha := range mr.Details.CommitsSHA {
			// Deterministic handling of multiple PR references to the same SHA.
			if v, ok := prForSHA[sha]; !ok || mr.IID < v {
				prForSHA[sha] = mr.IID
			}
		}
	}
	since := p.To.Add(-opt.OwnershipWindow)
	files := map[string]*fileFamiliarity{}
	get := func(path string) *fileFamiliarity {
		if files[path] == nil {
			files[path] = &fileFamiliarity{prior: map[int64]int{}, episodes: map[int64]map[string]int{}}
		}
		return files[path]
	}
	for _, c := range ds.Commits {
		if c.IsMerge || !c.AuthoredAt.Before(p.To) || !f.has(c.AuthorID) || c.AuthorID == 0 || IsBot(ds.Authors[c.AuthorID]) {
			continue
		}
		episode := c.AuthoredAt.UTC().Format("2006-01-02")
		if id, ok := prForSHA[c.SHA]; ok {
			episode = fmt.Sprintf("pr:%d", id)
		}
		for _, fc := range c.Files {
			if fc.Excluded {
				continue
			}
			file := get(fc.Path)
			if !c.AuthoredAt.Before(file.last) {
				file.last = c.AuthoredAt
				file.deleted = fc.Kind == "delete"
			}
			if !c.AuthoredAt.Before(since) {
				file.active = true
			}
			// A rename is real history, but path-only data does not reliably establish ancestry.
			if fc.PreviousPath != "" && fc.PreviousPath != fc.Path {
				prev := get(fc.PreviousPath)
				if !c.AuthoredAt.Before(prev.last) {
					prev.last = c.AuthoredAt
					prev.deleted = true
				}
			}
			w := KnowledgeEvidence(fc, c.Message)
			if w == 0 {
				continue
			}
			if file.episodes[c.AuthorID] == nil {
				file.episodes[c.AuthorID] = map[string]int{}
			}
			file.episodes[c.AuthorID][episode] = max(file.episodes[c.AuthorID][episode], w)
		}
	}
	// Preserve coarse prior history as bounded weak evidence only; aggregate data
	// cannot distinguish repetitions, reversions, cosmetic changes or dates.
	for _, old := range ds.EarlierChanges {
		if file := files[old.Path]; file != nil && file.active && !file.deleted && f.has(old.AuthorID) && old.AuthorID != 0 && !IsBot(ds.Authors[old.AuthorID]) && old.Lines > 0 {
			file.prior[old.AuthorID] = max(file.prior[old.AuthorID], min(25, old.Lines))
		}
	}
	known := KnowledgeCoverage{Version: 1}
	owned := map[int64]int{}
	supporting := map[int64]int{}
	for _, file := range files {
		if !file.active || file.deleted {
			continue
		}
		known.Tracked++
		if len(file.prior) > 0 {
			known.Prior++
		}
		values := map[int64]int{}
		for aid, v := range file.prior {
			values[aid] = v
		}
		for aid, episodes := range file.episodes {
			total, best := 0, 0
			for _, w := range episodes {
				total += w
				best = max(best, w)
			}
			// Several strong episodes are better than one but cannot dominate arbitrarily.
			values[aid] += best + min(best, total-best)
		}
		best, second, owner := 0, 0, int64(0)
		for aid, v := range values {
			if v > best || (v == best && v > 0 && aid < owner) {
				second = best
				best = v
				owner = aid
			} else if v > second {
				second = v
			}
		}
		candidates := 0
		for aid, v := range values {
			if v > 0 && v*3 >= best {
				candidates++
				supporting[aid]++
			}
		}
		if candidates > 1 {
			known.Multiple++
		}
		// No claim of a unique primary when there is insufficient/severely ambiguous evidence.
		if best == 0 || second*5 >= best*4 {
			known.Uncertain++
			continue
		}
		known.Clear++
		owned[owner]++
	}
	s.Summary.FilesTracked = known.Tracked
	for aid, n := range supporting {
		known.Candidates = append(known.Candidates, KnowledgeCandidate{Name: ds.Authors[aid].Name, Files: n, AuthorID: aid})
	}
	sort.Slice(known.Candidates, func(i, j int) bool {
		if known.Candidates[i].Files != known.Candidates[j].Files {
			return known.Candidates[i].Files > known.Candidates[j].Files
		}
		return known.Candidates[i].AuthorID < known.Candidates[j].AuthorID
	})
	s.Knowledge = known
	for aid, n := range owned {
		s.Ownership = append(s.Ownership, OwnerShare{AuthorID: aid, Name: ds.Authors[aid].Name, Files: n, Share: pct(n, known.Tracked)})
	}
	// Some individuals may have only the strongest weak evidence, but no candidate count
	// because the file lacks sufficient primary evidence; show this without ownership claims.
	sort.Slice(s.Ownership, func(i, j int) bool {
		if s.Ownership[i].Files != s.Ownership[j].Files {
			return s.Ownership[i].Files > s.Ownership[j].Files
		}
		return s.Ownership[i].AuthorID < s.Ownership[j].AuthorID
	})
	covered := 0
	count := 0
	for _, o := range s.Ownership {
		if o.Files == 0 {
			continue
		}
		covered += o.Files
		count++
		if covered*2 > known.Tracked {
			s.Summary.BusFactor = count
			break
		}
	}
	return owned
}
