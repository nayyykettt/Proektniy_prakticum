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
	if a.Email == "" && a.Login != "" {
		return strings.ToLower(a.Login)
	}
	email := strings.ToLower(a.Email)
	if k := meta.Accounts[email]; k != "" {
		return k
	}
	if meta.GitHub && strings.HasSuffix(email, "@users.noreply.github.com") {
		login := strings.TrimSuffix(email, "@users.noreply.github.com")
		if _, tail, ok := strings.Cut(login, "+"); ok {
			login = tail
		}
		if login != "" {
			return login
		}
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
			if f.Kind == "add" {
				delete(files, f.Path)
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
			if stack[key] == nil {
				stack[key] = map[string]int{}
			}
			stack[key][""]++
			stack[key][language(f.Path)]++
			t := touch{c.SHA, key, c.AuthoredAt.UTC(), f.Additions + f.Deletions}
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

const reviewIndexVersion = 2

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

// Индексируем одно ревью каждого участника на MR и каталог.
// При оценке учитываются только события, строго предшествующие PR.
type reviewIndex struct {
	first   time.Time
	modules map[string]map[string]map[int]time.Time
}

func buildReviewIndex(pulls []*domain.Pull) reviewIndex {
	idx := reviewIndex{modules: map[string]map[string]map[int]time.Time{}}
	for _, p := range pulls {
		if !p.FilesOK || !p.EventsOK {
			continue
		}
		for _, e := range p.Events {
			if !isReview(e.Kind) || !eligible(p, e.Actor) || e.At.Before(p.CreatedAt) || metrics.IsBot(domain.Author{Login: e.Actor}) {
				continue
			}
			if idx.first.IsZero() || e.At.Before(idx.first) {
				idx.first = e.At
			}
			for _, f := range p.Changes {
				if f.Excluded {
					continue
				}
				d := path.Dir(f.Path)
				idx.record(d, e.Actor, p.IID, e.At)
			}
		}
	}
	return idx
}

func (idx reviewIndex) record(dir, login string, iid int, at time.Time) {
	if idx.modules[dir] == nil {
		idx.modules[dir] = map[string]map[int]time.Time{}
	}
	people := idx.modules[dir]
	if people[login] == nil {
		people[login] = map[int]time.Time{}
	}
	if t := people[login][iid]; t.IsZero() || at.Before(t) {
		people[login][iid] = at
	}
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
		seen := map[int]bool{}
		for d := range dirs {
			for iid, t := range idx.modules[d][k] {
				if iid != p.IID && t.Before(p.CreatedAt) {
					seen[iid] = true
				}
			}
		}
		c := Candidate{Key: k, Reviews: len(seen)}
		c.Parts = [5]float64{float64(h.Files) / float64(len(paths)), confidence * (1 - math.Exp(-depth/2)), confidence * math.Exp2(-p.CreatedAt.Sub(h.Last).Hours()/24/float64(cfg.HalfLife)), 1 - math.Exp(-float64(c.Reviews)/3), 1 / (1 + float64(r.Waiting))}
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
