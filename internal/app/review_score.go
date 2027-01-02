package app

import (
	"context"
	"fmt"
	"maps"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/gitparse"
	"teampulse/internal/metrics"
)

type Reviewer struct {
	Key, Name, Login            string
	Active, Waiting, Late, Done int
	Responses                   []float64 `json:"-"`
	Median                      *float64
}

type Candidate struct {
	Key     string
	Score   float64
	Parts   [5]float64
	Reviews int
}

func authorKey(a domain.Author, meta domain.PullCache) string {
	if a.Verified && a.Login != "" {
		return strings.ToLower(a.Login)
	}
	email := strings.ToLower(a.Email)
	if k := meta.Accounts[email]; k != "" {
		return k
	}

	return fmt.Sprintf("git:%d", a.ID)
}

type touch struct {
	sha, key string
	at       time.Time
	lines    int
}

// Один хронологический проход при синхронизации. Для каждого PR снимаем
// состояние непосредственно перед его созданием, не применяя лимит визуализации.
func (a *App) indexPulls(ctx context.Context, id int64, pulls []*domain.Pull, meta domain.PullCache) error {
	authors, err := a.Store.ListAuthors(ctx, id)
	if err != nil {
		return err
	}
	keys := map[int64]string{}
	for _, au := range authors {
		if !metrics.IsBot(au) {
			keys[au.ID] = authorKey(au, meta)
		}
	}
	var todo []*domain.Pull
	for _, p := range pulls {
		if len(p.Changes) > 0 {
			todo = append(todo, p)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	slices.SortFunc(todo, func(x, y *domain.Pull) int { return x.CreatedAt.Compare(y.CreatedAt) })
	classifier := gitparse.NewClassifier(a.Cfg.ExcludePatterns)
	files := map[string][]touch{}
	dirs := map[string][]touch{}
	stack := map[string]map[string]int{}
	episodes := map[string]bool{}
	advance := func(at time.Time) {
		for len(todo) > 0 && !todo[0].CreatedAt.After(at) {
			todo[0].Stack = map[string]map[string]int{}
			for k, v := range stack {
				todo[0].Stack[k] = maps.Clone(v)
			}
			collectExperience(todo[0], files, dirs, classifier)
			todo = todo[1:]
		}
	}
	end := todo[len(todo)-1].CreatedAt.Add(time.Second)
	err = a.Store.WalkGraphCommits(ctx, id, domain.Period{From: time.Unix(0, 0), To: end}, func(c domain.Commit) {
		advance(c.AuthoredAt)
		key := keys[c.AuthorID]
		var moved map[string][]touch
		for _, f := range c.Files {
			if f.PreviousPath != "" {
				if moved == nil {
					moved = map[string][]touch{}
				}
				moved[f.Path] = files[f.PreviousPath]
				delete(files, f.PreviousPath)
			}
		}
		for _, f := range c.Files {
			if f.PreviousPath != "" {
				files[f.Path] = moved[f.Path]
			}
			if f.Kind == "add" || f.Kind == "added" {
				delete(files, f.Path)
			}
			if f.Kind == "delete" || f.Kind == "deleted" || f.Kind == "removed" {
				delete(files, f.Path)
				continue
			}
			if key == "" || f.Excluded {
				if f.Kind == "delete" {
					delete(files, f.Path)
				}
				continue
			}
			if ignored(domain.PullFile{FileChange: f}) {
				continue
			}
			weight := metrics.KnowledgeEvidence(f, c.Message)
			episode := key + "\x00" + f.Path + "\x00" + c.AuthoredAt.UTC().Format(time.DateOnly)
			if weight <= 0 || episodes[episode] {
				continue
			}
			episodes[episode] = true
			if stack[key] == nil {
				stack[key] = map[string]int{}
			}
			stack[key][""]++
			stack[key][language(f.Path)]++
			t := touch{c.SHA, key, c.AuthoredAt.UTC(), weight}
			files[f.Path] = append(files[f.Path], t)
			d := path.Dir(f.Path)
			dirs[d] = append(dirs[d], t)
			if f.Kind == "delete" {
				delete(files, f.Path)
			}
		}
	})
	if err == nil {
		advance(end)
	}
	return err
}

const reviewIndexVersion = 3

func collectExperience(p *domain.Pull, files, dirs map[string][]touch, filter *gitparse.Classifier) {
	p.IndexVersion = reviewIndexVersion
	p.History = map[string]*domain.Experience{}
	p.DirectoryHistory = map[string]domain.DirectoryExperience{}
	affected := map[string]int{}
	direct := map[string]map[string]int{}
	days := map[string]map[string]bool{}
	volume := map[string]int{}
	omit := map[string]bool{}
	for _, sha := range p.CommitsSHA {
		omit[sha] = true
	}
	for i := range p.Changes {
		f := &p.Changes[i]
		f.People = map[string]*domain.FileHistory{}
		f.Excluded = f.Excluded || filter.Excluded(f.Path)
		if ignored(*f) {
			continue
		}
		dir := path.Dir(f.Path)
		affected[dir]++
		if direct[dir] == nil {
			direct[dir] = map[string]int{}
		}
		name := f.Path
		if f.PreviousPath != "" {
			name = f.PreviousPath
		}
		hits := files[name]
		fallback := len(hits) == 0 && (f.Kind == "added" || f.Kind == "add")
		if fallback {
			hits = dirs[path.Dir(name)]
		}
		seen := map[string]bool{}
		for _, t := range hits {
			if omit[t.sha] || !t.at.Before(p.CreatedAt) {
				continue
			}
			h := p.History[t.key]
			if h == nil {
				h = &domain.Experience{}
				p.History[t.key] = h
				days[t.key] = map[string]bool{}
			}
			if !seen[t.key] {
				if fallback {
					h.Modules++
				} else {
					h.Files++
					direct[dir][t.key]++
				}
				seen[t.key] = true
			}
			if !fallback {
				m := f.People[t.key]
				if m == nil {
					m = &domain.FileHistory{}
					f.People[t.key] = m
				}
				m.Count++
				m.Last = t.at
			}
			if t.at.After(h.Last) {
				h.Last = t.at
			}
			if _, ok := volume[t.sha]; !ok {
				h.Commits++
			}
			n := min(t.lines, 300-volume[t.sha])
			volume[t.sha] += n
			h.Lines += n
			days[t.key][t.at.Format(time.DateOnly)] = true
			h.Days = len(days[t.key])
		}
	}
	// Scan each directory once. Files already attributed directly do not
	// earn directory credit a second time, including renamed files.
	for dir, count := range affected {
		seen := map[string]bool{}
		for _, t := range dirs[dir] {
			if omit[t.sha] || !t.at.Before(p.CreatedAt) {
				continue
			}
			h := p.DirectoryHistory[t.key]
			if !seen[t.key] {
				h.Modules++
				h.Files += count - direct[dir][t.key]
				seen[t.key] = true
			}
			if t.at.After(h.Last) {
				h.Last = t.at
			}
			p.DirectoryHistory[t.key] = h
		}
	}
}

func eligible(p *domain.Pull, key string) bool {
	return key != "" && !strings.EqualFold(key, p.AuthorLogin) && !slices.ContainsFunc(p.ExcludedAuthors, func(alias string) bool {
		return strings.EqualFold(key, alias)
	})
}

// A review decision without file scope is only weak evidence of familiarity
// with the affected directories. Revoked decisions cease counting only after
// their withdrawal (historical recommendations must not see future events).
type reviewEvidence struct {
	start, end time.Time
	strong     bool
}
type reviewIndex struct {
	first   time.Time
	modules map[string]map[string]map[int][]*reviewEvidence
}

func buildReviewIndex(pulls []*domain.Pull) reviewIndex {
	idx := reviewIndex{modules: map[string]map[string]map[int][]*reviewEvidence{}}
	for _, p := range pulls {
		if !p.FilesOK || !p.EventsOK || p.ProviderBot {
			continue
		}
		events := slices.Clone(p.Events)
		slices.SortStableFunc(events, func(a, b domain.ReviewEvent) int { return a.At.Compare(b.At) })
		byID := map[int64][]*reviewEvidence{}
		byActor := map[string][]*reviewEvidence{}
		seen := map[string]bool{}
		for _, e := range events {
			if e.At.Before(p.CreatedAt) || e.At.IsZero() || (p.MergedAt != nil && !e.At.Before(*p.MergedAt)) {
				continue
			}
			if e.Kind == "dismissed" {
				entries := byID[e.ReviewID]
				if strings.HasPrefix(e.EventKey, "t1:") {
					entries = byActor[e.Actor]
				}
				for _, x := range entries {
					if x.end.IsZero() {
						x.end = e.At
					}
				}
				continue
			}
			if (e.Kind != "approved" && e.Kind != "changes") || (e.EventKey == "" && e.ReviewID <= 0) ||
				!eligible(p, e.Actor) || (p.ProviderAuthorID != 0 && e.ActorID == p.ProviderAuthorID) || metrics.IsBot(domain.Author{Login: e.Actor}) {
				continue
			}
			key := e.EventKey
			if key == "" {
				key = fmt.Sprintf("review:%d", e.ReviewID)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			if idx.first.IsZero() || e.At.Before(idx.first) {
				idx.first = e.At
			}
			modules := map[string]bool{}
			for _, f := range p.Changes {
				if ignored(f) {
					continue
				}
				d := path.Dir(f.Path)
				scoped := e.Path != "" && e.Path == f.Path
				modules[d] = modules[d] || scoped
			}
			for d, strong := range modules {
				x := &reviewEvidence{start: e.At, strong: strong}
				if idx.modules[d] == nil {
					idx.modules[d] = map[string]map[int][]*reviewEvidence{}
				}
				if idx.modules[d][e.Actor] == nil {
					idx.modules[d][e.Actor] = map[int][]*reviewEvidence{}
				}
				idx.modules[d][e.Actor][p.IID] = append(idx.modules[d][e.Actor][p.IID], x)
				byID[e.ReviewID] = append(byID[e.ReviewID], x)
				byActor[e.Actor] = append(byActor[e.Actor], x)
			}
		}
	}
	return idx
}

func (idx reviewIndex) experience(dirs []string, key string, exclude int, when time.Time) (count, strong int, weighted float64) {
	seen := map[int]bool{}
	for _, d := range dirs {
		for iid, entries := range idx.modules[d][key] {
			if iid == exclude {
				continue
			}
			for _, x := range entries {
				if !x.start.Before(when) || (!x.end.IsZero() && !when.Before(x.end)) {
					continue
				}
				seen[iid] = seen[iid] || x.strong
			}
		}
	}
	for _, scoped := range seen {
		if scoped {
			strong++
			weighted += 1
		} else {
			weighted += .25
		}
	}
	return len(seen), strong, weighted
}

func rankPull(p *domain.Pull, idx reviewIndex, people map[string]*Reviewer, cfg domain.ReviewConfig) ([]Candidate, bool) {
	paths, dirs := map[string]bool{}, map[string]bool{}
	for _, f := range p.Changes {
		if !f.Excluded {
			paths[f.Path] = true
			dirs[path.Dir(f.Path)] = true
			if f.PreviousPath != "" {
				dirs[path.Dir(f.PreviousPath)] = true
			}
		}
	}
	if len(paths) == 0 || !p.FilesOK || p.MissingCommits {
		return nil, false
	}
	available := !idx.first.IsZero() && idx.first.Before(p.CreatedAt)
	var out []Candidate
	for k, h := range p.History {
		r := people[k]
		if r == nil || h.Files+h.Modules == 0 || !eligible(p, k) {
			continue
		}
		confidence := float64(h.Files) + .25*float64(h.Modules)
		confidence /= float64(h.Files + h.Modules)
		depth := .25*math.Log1p(float64(h.Commits)) + .5*math.Log1p(float64(h.Days)) + .25*math.Log1p(float64(h.Lines)/30)
		count, _, weight := idx.experience(slices.Collect(maps.Keys(dirs)), k, p.IID, p.CreatedAt)
		c := Candidate{Key: k, Reviews: count}
		c.Parts = [5]float64{float64(h.Files) / float64(len(paths)), confidence * (1 - math.Exp(-depth/2)), confidence * math.Exp2(-p.CreatedAt.Sub(h.Last).Hours()/24/float64(cfg.HalfLife)), 1 - math.Exp(-weight/3), 1 / (1 + float64(r.Waiting))}
		var total float64
		for i, w := range cfg.Weights {
			if i == 3 && !available {
				continue
			}
			total += w
			c.Score += w * c.Parts[i]
		}
		c.Score = 100 * c.Score / total
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Candidate) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out, available
}
