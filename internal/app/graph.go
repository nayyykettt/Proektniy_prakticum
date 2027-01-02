package app

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"teampulse/internal/domain"
	"teampulse/internal/gitparse"
	"teampulse/internal/metrics"
)

type GraphAuthor struct {
	domain.Author
	Visible bool `json:"visible"`
	Files   int  `json:"files"`
	Shared  int  `json:"shared"`
	Commits int  `json:"commits"`
}
type GraphEdge struct {
	Author  int64 `json:"author"`
	Commits int   `json:"commits"`
	Added   int   `json:"added"`
	Deleted int   `json:"deleted"`
	Partial bool  `json:"partial,omitempty"`
}
type GraphFile struct {
	Path       string       `json:"path"`
	Last       time.Time    `json:"last"`
	Commits    int          `json:"commits"`
	Edges      []*GraphEdge `json:"edges"`
	byAuthor   map[int64]*GraphEdge
	LastSHA    string `json:"last_sha"`
	LastAuthor int64  `json:"last_author"`
	LastPath   string `json:"last_path"`
}
type Graph struct {
	Focus   int64          `json:"focus"`
	Authors []*GraphAuthor `json:"authors"`
	Files   []*GraphFile   `json:"files"`
	Matches int            `json:"matches"`
	Shared  int            `json:"shared"`
}
type GraphFilter struct {
	Author       int64
	Mode, Search string
	Limit        int
}

func (a *App) Graph(ctx context.Context, id int64, p domain.Period, q GraphFilter) (Graph, error) {
	g := Graph{Focus: q.Author, Authors: []*GraphAuthor{}, Files: []*GraphFile{}}
	if q.Limit < 2 || q.Limit > 300 || (q.Mode != "" && q.Mode != "all" && q.Mode != "shared" && q.Mode != "solo") {
		return g, fmt.Errorf("%w: проверьте режим и лимит графа", domain.ErrInvalid)
	}
	authors, err := a.Store.ListAuthors(ctx, id)
	if err != nil {
		return g, err
	}
	people := map[int64]*GraphAuthor{}
	for _, author := range authors {
		if metrics.IsBot(author) {
			continue
		}
		d := &GraphAuthor{Author: author}
		people[d.ID] = d
		g.Authors = append(g.Authors, d)
	}
	if q.Author != 0 && people[q.Author] == nil {
		return g, fmt.Errorf("%w: автор не найден", domain.ErrInvalid)
	}
	active := map[string]*GraphFile{}
	var files []*GraphFile
	err = a.Store.WalkGraphCommits(ctx, id, p, func(c domain.Commit) {
		d := people[c.AuthorID]
		if d != nil {
			d.Commits++
		}
		// Сначала освобождаем старые пути, в том числе при цепочке перемещений.
		var moved map[string]*GraphFile
		for _, f := range c.Files {
			if f.PreviousPath != "" {
				if moved == nil {
					moved = map[string]*GraphFile{}
				}
				moved[f.Path] = active[f.PreviousPath]
				delete(active, f.PreviousPath)
			}
		}
		for _, f := range c.Files {
			file := active[f.Path]
			if f.PreviousPath != "" {
				file = moved[f.Path]
			}
			if f.Kind == "add" {
				file = nil
			}
			if file == nil && (d == nil || f.Excluded) {
				delete(active, f.Path)
				continue
			}
			if file == nil {
				file = &GraphFile{byAuthor: map[int64]*GraphEdge{}}
			}
			file.Path = f.Path
			if f.Kind == "delete" {
				delete(active, f.Path)
			} else {
				active[f.Path] = file
			}
			if d == nil || f.Excluded || file.LastSHA == c.SHA {
				continue
			}
			if file.Commits == 0 {
				files = append(files, file)
			}
			file.LastSHA, file.LastAuthor, file.LastPath = c.SHA, d.ID, f.Path
			file.Last = c.AuthoredAt
			file.Commits++
			edge := file.byAuthor[d.ID]
			if edge == nil {
				d.Files++
				edge = &GraphEdge{Author: d.ID}
				file.byAuthor[d.ID] = edge
				file.Edges = append(file.Edges, edge)
			}
			edge.Commits++
			edge.Added += f.Additions
			edge.Deleted += f.Deletions
			edge.Partial = edge.Partial || f.Binary
		}
	})
	if err != nil {
		return g, err
	}
	for _, d := range g.Authors {
		if q.Author == 0 && (g.Focus == 0 || d.Files > people[g.Focus].Files) {
			g.Focus = d.ID
		}
	}
	search := strings.ToLower(strings.TrimSpace(q.Search))
	for _, f := range files {
		if f.byAuthor[g.Focus] == nil {
			continue
		}
		shared := len(f.Edges) > 1
		if shared {
			g.Shared++
		}
		match := search == "" || strings.Contains(strings.ToLower(f.Path), search)
		for _, edge := range f.Edges {
			d := people[edge.Author]
			if d.ID != g.Focus {
				d.Shared++
			}
			if !match {
				match = strings.Contains(strings.ToLower(d.Name+" "+d.Email+" "+d.Login), search)
			}
		}
		if !match || q.Mode == "shared" && !shared || q.Mode == "solo" && shared {
			continue
		}
		g.Files = append(g.Files, f)
	}
	sort.SliceStable(g.Authors, func(i, j int) bool { return g.Authors[i].Shared > g.Authors[j].Shared })
	sort.SliceStable(g.Files, func(i, j int) bool {
		x, y := g.Files[i], g.Files[j]
		if x.Commits != y.Commits {
			return x.Commits > y.Commits
		}
		return x.Path < y.Path
	})
	g.Matches = len(g.Files)
	// Панель сохраняет всех участников файла даже при ограничении узлов.
	visible := map[int64]bool{g.Focus: true}
	for i, f := range g.Files {
		sort.Slice(f.Edges, func(i, j int) bool {
			x, y := f.Edges[i], f.Edges[j]
			if x.Commits != y.Commits {
				return x.Commits > y.Commits
			}
			return x.Author < y.Author
		})
		if i+len(visible) >= q.Limit {
			g.Files = g.Files[:i]
			break
		}
		for _, e := range f.Edges {
			if i+1+len(visible) >= q.Limit {
				break
			}
			visible[e.Author] = true
		}
	}
	for _, d := range g.Authors {
		d.Visible = visible[d.ID]
	}
	return g, nil
}

func (a *App) GraphPreview(ctx context.Context, id int64, sha, path string) (gitparse.Preview, error) {
	f, message, err := a.Store.GraphChange(ctx, id, sha, path)
	if err != nil {
		return gitparse.Preview{}, err
	}
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return gitparse.Preview{}, err
	}
	preview := gitparse.FilePreview(ctx, p.RepoURL, a.repoDir(id), a.Cfg.AllowLocalRepos, sha, f)
	preview.Message = message
	return preview, nil
}

type RepositoryTree struct {
	SHA     string   `json:"sha"`
	Paths   []string `json:"paths"`
	Matches int      `json:"matches"`
}

func (a *App) Snapshot(ctx context.Context, id int64) (*object.Commit, error) {
	p, err := a.Store.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.LastSyncedSHA == "" {
		return nil, domain.ErrNotFound
	}
	return gitparse.CachedCommit(ctx, p.RepoURL, a.repoDir(id), a.Cfg.AllowLocalRepos, p.LastSyncedSHA)
}

func (a *App) RepositoryTree(ctx context.Context, id int64, search string, offset, limit int) (RepositoryTree, error) {
	out := RepositoryTree{Paths: []string{}}
	if offset < 0 || limit < 1 || limit > 300 {
		return out, domain.ErrInvalid
	}
	commit, err := a.Snapshot(ctx, id)
	if err != nil {
		return out, err
	}
	out.SHA = commit.Hash.String()
	tree, err := commit.Tree()
	if err != nil {
		return out, err
	}
	walk := object.NewTreeWalker(tree, true, nil)
	defer walk.Close()
	search = strings.ToLower(strings.TrimSpace(search))
	for {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		path, entry, err := walk.Next()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if entry.Mode == filemode.Dir || !strings.Contains(strings.ToLower(path), search) {
			continue
		}
		if out.Matches >= offset && len(out.Paths) < limit {
			out.Paths = append(out.Paths, path)
		}
		out.Matches++
	}
}
