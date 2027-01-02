// Package gitparse клонирует репозитории и извлекает из них историю коммитов.
package gitparse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"teampulse/internal/domain"
)

// ErrEmptyRepo — в репозитории ещё нет коммитов.
var ErrEmptyRepo = errors.New("репозиторий пуст")

const maxMessageLen = 4000

// IsLocalPath сообщает, что источник — путь на диске, а не URL.
func IsLocalPath(src string) bool {
	return !strings.Contains(src, "://") || strings.HasPrefix(src, "file://")
}

// open возвращает репозиторий, готовый к чтению: локальный открывает на месте,
// удалённый клонирует в dir (bare) или обновляет существующий клон через fetch.
func open(ctx context.Context, src, dir, token string) (*git.Repository, error) {
	if IsLocalPath(src) {
		repo, err := git.PlainOpenWithOptions(strings.TrimPrefix(src, "file://"), &git.PlainOpenOptions{DetectDotGit: true})
		if err != nil {
			return nil, fmt.Errorf("открытие локального репозитория: %w", err)
		}
		return repo, nil
	}
	var auth transport.AuthMethod
	if token != "" {
		auth = &githttp.BasicAuth{Username: "oauth2", Password: token}
	}
	if repo, err := git.PlainOpen(dir); err == nil {
		// A SIGKILL during the first clone can leave a valid bare store whose
		// local HEAD never got published. Fetch alone only updates remote refs
		// and cannot repair that HEAD. Re-clone this managed cache.
		origin, originErr := repo.Remote("origin")
		_, headErr := repo.Head()
		unborn := errors.Is(headErr, plumbing.ErrReferenceNotFound)
		switch {
		case originErr != nil:
			// PlainInit may also have finished before origin was configured.
			if !(unborn && errors.Is(originErr, git.ErrRemoteNotFound)) {
				return nil, errors.New("адрес origin в локальном клоне не совпадает с адресом проекта")
			}
		case len(origin.Config().URLs) != 1 || origin.Config().URLs[0] != src:
			// Never reuse or replace an unexpected origin, even with no HEAD.
			return nil, errors.New("адрес origin в локальном клоне не совпадает с адресом проекта")
		case !unborn:
			if headErr != nil {
				return nil, fmt.Errorf("чтение HEAD локального клона: %w", headErr)
			}
			err = origin.FetchContext(ctx, &git.FetchOptions{RemoteURL: src, Auth: auth, Force: true, Prune: true, Tags: git.NoTags})
			if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
				return nil, describe(err)
			}
			return repo, nil
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, fmt.Errorf("очистка неполного локального клона: %w", err)
	}
	repo, err := git.PlainCloneContext(ctx, dir, true, &git.CloneOptions{URL: src, Auth: auth, Tags: git.NoTags})
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, describe(err)
	}
	return repo, nil
}

// describe переводит ошибки транспорта в понятные пользователю.
func describe(err error) error {
	switch {
	case errors.Is(err, transport.ErrEmptyRemoteRepository):
		return ErrEmptyRepo
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed):
		return errors.New("доступ к репозиторию запрещён: укажите корректный токен")
	case errors.Is(err, transport.ErrRepositoryNotFound):
		return errors.New("репозиторий не найден (проверьте URL и права токена)")
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("превышено время клонирования (CLONE_TIMEOUT)")
	}
	return fmt.Errorf("git: %w", err)
}

// ResolveBranch находит коммит-вершину ветки. Пустое имя — ветка по умолчанию.
func ResolveBranch(repo *git.Repository, branch string) (plumbing.Hash, error) {
	return resolveBranch(repo, branch, false)
}

// ResolveRemoteBranch читает обновлённую fetch ссылку управляемого клона.
func ResolveRemoteBranch(repo *git.Repository, branch string) (plumbing.Hash, error) {
	return resolveBranch(repo, branch, true)
}

func resolveBranch(repo *git.Repository, branch string, remote bool) (plumbing.Hash, error) {
	if branch == "" {
		head, err := repo.Head()
		if err != nil {
			if errors.Is(err, plumbing.ErrReferenceNotFound) {
				return plumbing.ZeroHash, ErrEmptyRepo
			}
			return plumbing.ZeroHash, err
		}
		if !head.Name().IsBranch() { // detached HEAD локального репозитория
			return head.Hash(), nil
		}
		branch = head.Name().Short()
	}
	name := plumbing.NewBranchReferenceName(branch)
	if name.Validate() != nil {
		return plumbing.ZeroHash, errors.New("некорректное имя ветки")
	}
	if remote {
		name = plumbing.NewRemoteReferenceName("origin", branch)
	}
	if ref, err := repo.Reference(name, true); err == nil {
		return ref.Hash(), nil
	}
	return plumbing.ZeroHash, fmt.Errorf("ветка %q не найдена", branch)
}

// Result — итог разбора истории.
type Result struct {
	Commits     []domain.Commit
	HeadSHA     string
	Unreachable map[string]bool // ранее импортированные SHA вне истории текущей ветки
	Truncated   bool            // достигнут лимит MaxCommits, остальная история догрузится при следующих синхронизациях
	Skipped     int             // коммиты с некорректными датами
}

// ParseOptions — параметры разбора.
type ParseOptions struct {
	Known      map[string]bool // уже загруженные коммиты
	MaxCommits int
	Classifier *Classifier
	Now        time.Time
}

// Parse обходит историю от head и возвращает новые коммиты со статистикой файлов.
func Parse(ctx context.Context, repo *git.Repository, head plumbing.Hash, opt ParseOptions) (Result, error) {
	res := Result{HeadSHA: head.String(), Unreachable: maps.Clone(opt.Known)}
	if opt.Classifier == nil {
		opt.Classifier = NewClassifier(nil)
	}
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	iter, err := repo.Log(&git.LogOptions{From: head, Order: git.LogOrderCommitterTime})
	if err != nil {
		return res, err
	}
	defer iter.Close()
	err = iter.ForEach(func(c *object.Commit) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		sha := c.Hash.String()
		indexed, existing := opt.Known[sha]
		delete(res.Unreachable, sha)
		if indexed {
			return nil
		}
		if opt.MaxCommits > 0 && len(res.Commits) >= opt.MaxCommits {
			res.Truncated = true
			// Лимит ограничивает расчёт diff. Для сверки истории всё ещё
			// нужно найти старые SHA, в том числе за границей этой пачки.
			if len(res.Unreachable) == 0 {
				return storer.ErrStop
			}
			return nil
		}
		when, ok := validTime(c, opt.Now)
		if !ok {
			res.Skipped++
			return nil
		}
		_, offset := when.Zone()
		dc := domain.Commit{
			SHA: sha, RefreshPaths: existing,
			AuthorName:  clean(c.Author.Name),
			AuthorEmail: strings.ToLower(clean(c.Author.Email)),
			AuthoredAt:  when.UTC(),
			TZOffset:    offset / 60,
			Message:     truncate(clean(strings.TrimSpace(c.Message)), maxMessageLen),
			IsMerge:     c.NumParents() > 1,
		}
		if dc.AuthorEmail == "" {
			dc.AuthorEmail = strings.ToLower(strings.ReplaceAll(dc.AuthorName, " ", ".")) + "@unknown"
		}
		// У merge-коммитов diff повторяет уже учтённые изменения — не считаем.
		if !dc.IsMerge {
			tree, err := c.Tree()
			if err != nil {
				return err
			}
			parent := &object.Tree{}
			if c.NumParents() > 0 {
				prev, err := c.Parent(0)
				if err != nil {
					return err
				}
				parent, err = prev.Tree()
				if err != nil {
					return err
				}
			}
			patch, err := parent.PatchContext(ctx, tree)
			if err != nil {
				return fmt.Errorf("статистика коммита %s: %w", sha[:8], err)
			}
			stats := patch.Stats()
			for _, fp := range patch.FilePatches() {
				from, to := fp.Files()
				if from == nil && to == nil {
					continue
				}
				f := domain.FileChange{Binary: fp.IsBinary()}
				if to != nil {
					f.Path = to.Path()
				} else {
					f.Path = from.Path()
					f.Kind = "delete"
				}
				if from == nil {
					f.Kind = "add"
				} else if from.Path() != f.Path {
					f.PreviousPath = from.Path()
					// При переносе неизменённого объекта число изменённых строк точно равно нулю.
					if from.Hash() == to.Hash() {
						f.Binary = false
					}
				}
				f.Path = strings.ToValidUTF8(f.Path, "�")
				f.PreviousPath = strings.ToValidUTF8(f.PreviousPath, "�")
				f.Excluded = opt.Classifier.Excluded(f.Path)
				f.IsTest = IsTest(f.Path)
				// go-git пропускает патчи без строк в Stats (включая чистые переименования).
				if len(fp.Chunks()) > 0 {
					f.Additions, f.Deletions = stats[0].Addition, stats[0].Deletion
					stats = stats[1:]
				}
				dc.Files = append(dc.Files, f)
				if !f.Excluded {
					dc.Additions += f.Additions
					dc.Deletions += f.Deletions
					dc.FilesChanged++
				}
			}
		}
		res.Commits = append(res.Commits, dc)
		return nil
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return res, err
	}
	return res, nil
}

// validTime защищает от «сломанных» дат (1970 год, будущее): берём дату автора,
// при её некорректности — дату коммиттера.
func validTime(c *object.Commit, now time.Time) (time.Time, bool) {
	minT := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	maxT := now.Add(48 * time.Hour)
	for _, t := range []time.Time{c.Author.When, c.Committer.When} {
		if t.After(minT) && t.Before(maxT) {
			return t, true
		}
	}
	return time.Time{}, false
}

func clean(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	return strings.TrimSpace(s)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
