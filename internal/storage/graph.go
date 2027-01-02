package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"teampulse/internal/domain"
)

// WalkGraphCommits держит в памяти только один коммит без текста сообщения.
// При одинаковом времени импорта потомки обычно записаны раньше родителей.
func (s *Store) WalkGraphCommits(ctx context.Context, id int64, p domain.Period, visit func(domain.Commit)) error {
	rows, err := s.db.QueryContext(ctx, `SELECT c.sha,c.author_id,c.authored_at,c.paths_indexed,
 COALESCE(f.path,''), COALESCE(f.previous_path,''), COALESCE(f.change_kind,''),
 COALESCE(f.additions,0),COALESCE(f.deletions,0),COALESCE(f.binary_file,0),COALESCE(f.excluded,0)
 FROM commits c LEFT JOIN file_changes f USING(project_id,sha)
 WHERE c.project_id=? AND c.is_merge=0 AND c.authored_at>=? AND c.authored_at<?
 ORDER BY c.authored_at,c.rowid DESC`, id, unix(p.From), unix(p.To))
	if err != nil {
		return err
	}
	defer rows.Close()
	var c domain.Commit
	for rows.Next() {
		var sha string
		var author, at int64
		var indexed bool
		var f domain.FileChange
		if err := rows.Scan(&sha, &author, &at, &indexed, &f.Path, &f.PreviousPath, &f.Kind, &f.Additions, &f.Deletions, &f.Binary, &f.Excluded); err != nil {
			return err
		}
		if sha != c.SHA {
			if c.SHA != "" {
				visit(c)
			}
			c = domain.Commit{SHA: sha, AuthorID: author, AuthoredAt: fromUnix(at)}
		}
		if !indexed && f.PreviousPath != "" {
			f.Path = strings.TrimPrefix(f.Path, f.PreviousPath+" => ")
		}
		if f.Path != "" {
			c.Files = append(c.Files, f)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if c.SHA != "" {
		visit(c)
	}
	return nil
}

// GraphChange разрешает просмотр только импортированной пары коммит/путь проекта.
func (s *Store) GraphChange(ctx context.Context, id int64, sha, path string) (domain.FileChange, string, error) {
	var f domain.FileChange
	var message string
	err := s.db.QueryRowContext(ctx, `SELECT f.path,f.previous_path,f.change_kind,c.message
 FROM file_changes f JOIN commits c USING(project_id,sha)
 WHERE f.project_id=? AND f.sha=? AND f.excluded=0 AND c.is_merge=0
 AND (f.path=? OR (c.paths_indexed=0 AND f.previous_path<>'' AND f.path=f.previous_path || ' => ' || ?))`, id, sha, path, path).Scan(&f.Path, &f.PreviousPath, &f.Kind, &message)
	if errors.Is(err, sql.ErrNoRows) {
		err = domain.ErrNotFound
	}
	f.Path = path
	return f, message, err
}
