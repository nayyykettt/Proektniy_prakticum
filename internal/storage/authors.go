package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
)

// resolveAuthor links authoritative provider logins and declared Git emails as
// distinct identity kinds. A shared display name is never identity evidence.
func resolveAuthor(ctx context.Context, tx *sql.Tx, projectID int64, name, email, login string) (int64, error) {
	name = strings.TrimSpace(name)
	keys := []struct{ kind, value string }{
		{"email", strings.ToLower(strings.TrimSpace(email))},
		{"login", strings.ToLower(strings.TrimSpace(login))},
		{"name", strings.ToLower(name)},
	}
	var id int64
	// Provider login takes precedence. Existing links are kept; imports never
	// auto-union two previously distinct identities.
	for _, k := range []struct{ kind, value string }{keys[1], keys[0]} {
		if k.value == "" {
			continue
		}
		err := tx.QueryRowContext(ctx, `SELECT author_id FROM author_aliases WHERE project_id=? AND kind=? AND value=?`,
			projectID, k.kind, k.value).Scan(&id)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	if id == 0 {
		if name == "" {
			name = firstNonEmpty(login, email, "unknown")
		}
		// Current callers with a login use the provider API, not a Git header.
		// Provider account identity is sufficient to identify the account,
		// whereas declared Git email alone is not.
		incoming := domain.Author{Name: name, Email: keys[0].value, Login: keys[1].value}
		verified, source := 0, ""
		if incoming.Login != "" && incoming.Email == "" && !metrics.IsBot(incoming) {
			verified, source = 1, "provider"
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO authors(project_id,name,email,login,verified,verification_source) VALUES (?,?,?,?,?,?)`,
			projectID, name, keys[0].value, keys[1].value, verified, source)
		if err != nil {
			return 0, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	}
	for _, k := range keys {
		if k.value == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO author_aliases(project_id,kind,value,author_id) VALUES (?,?,?,?)`,
			projectID, k.kind, k.value, id); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// resolveProviderAuthor preserves authoritative provider bot classification.
func resolveProviderAuthor(ctx context.Context, tx *sql.Tx, projectID int64, name, login string, bot bool) (int64, error) {
	id, err := resolveAuthor(ctx, tx, projectID, name, "", login)
	if err != nil || !bot {
		return id, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE authors SET verified=0,verification_source='provider_bot' WHERE project_id=? AND id=?`, projectID, id)
	return id, err
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ListAuthors возвращает авторов проекта.
func (s *Store) ListAuthors(ctx context.Context, projectID int64) ([]domain.Author, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, email, login, verified, verification_source FROM authors WHERE project_id=? ORDER BY name COLLATE NOCASE`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Author
	for rows.Next() {
		var a domain.Author
		if err := rows.Scan(&a.ID, &a.Name, &a.Email, &a.Login, &a.Verified, &a.VerificationSource); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetAuthorVerified records the project owner's explicit confirmation or revocation.
func (s *Store) SetAuthorVerified(ctx context.Context, projectID, authorID int64, verified bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var a domain.Author
		if err := tx.QueryRowContext(ctx, `SELECT name,email,login,verification_source FROM authors WHERE project_id=? AND id=?`, projectID, authorID).Scan(&a.Name, &a.Email, &a.Login, &a.VerificationSource); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return domain.ErrNotFound
			}
			return err
		}
		if verified && (a.VerificationSource == "provider_bot" || metrics.IsBot(a)) {
			return fmt.Errorf("%w: бот не является участником", domain.ErrInvalid)
		}
		res, err := tx.ExecContext(ctx, `UPDATE authors SET verified=?,verification_source=CASE WHEN verification_source='provider_bot' THEN verification_source ELSE 'owner' END WHERE project_id=? AND id=?`, boolInt(verified), projectID, authorID)
		if err != nil {
			return err
		}
		return mustAffect(res)
	})
}

// MergeAuthors переносит всю активность автора src на dst (разные email одного человека).
func (s *Store) MergeAuthors(ctx context.Context, projectID, dst, src int64) error {
	if dst == src {
		return fmt.Errorf("%w: нельзя объединить автора с самим собой", domain.ErrInvalid)
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM authors WHERE project_id=? AND id IN (?, ?)`, projectID, dst, src).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			return domain.ErrNotFound
		}
		var people [2]domain.Author
		for i, id := range []int64{dst, src} {
			a := &people[i]
			if err := tx.QueryRowContext(ctx, `SELECT name,email,login,verification_source FROM authors WHERE project_id=? AND id=?`, projectID, id).Scan(&a.Name, &a.Email, &a.Login, &a.VerificationSource); err != nil {
				return err
			}
		}
		if metrics.IsBot(people[0]) != metrics.IsBot(people[1]) || (people[0].VerificationSource == "provider_bot") != (people[1].VerificationSource == "provider_bot") {
			return fmt.Errorf("%w: нельзя объединить бота и человека", domain.ErrInvalid)
		}
		// An owner-reviewed merge can attach missing contact aliases. It does not
		// create a new verification approval for an unverified target.
		if _, err := tx.ExecContext(ctx, `UPDATE authors SET email=CASE WHEN email='' THEN ? ELSE email END,login=CASE WHEN login='' THEN ? ELSE login END WHERE project_id=? AND id=?`, people[1].Email, people[1].Login, projectID, dst); err != nil {
			return err
		}
		now := time.Now().UTC()
		// Copy membership evidence to the canonical identity without destroying
		// the old recorded intervals used by immutable result events.
		if err := mergeMemberships(ctx, tx, dst, src, now); err != nil {
			return err
		}
		stmts := []string{
			`UPDATE commits SET author_id=? WHERE author_id=?`,
			`UPDATE merge_requests SET author_id=? WHERE author_id=?`,
			`UPDATE issues SET assignee_id=? WHERE assignee_id=?`,
			`UPDATE board_awards SET author_id=? WHERE author_id=?`,
			`UPDATE accepted_tasks SET author_id=? WHERE author_id=?`,
			`UPDATE OR IGNORE task_work SET author_id=? WHERE author_id=?`,
			`UPDATE delivery_reviews SET author_id=? WHERE author_id=?`,
			`UPDATE delivery_reviews SET reviewer_id=? WHERE reviewer_id=?`,
			`UPDATE released_changes SET author_id=? WHERE author_id=?`,
			`UPDATE OR IGNORE mr_reviews SET author_id=? WHERE author_id=?`,
			`UPDATE mr_review_events SET author_id=? WHERE author_id=?`,
			`UPDATE OR IGNORE author_aliases SET author_id=? WHERE author_id=?`,
			`UPDATE OR IGNORE team_members SET author_id=? WHERE author_id=?`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q, dst, src); err != nil {
				return err
			}
		}
		// Остатки (дубли ревью/членства) удаляются каскадно вместе с автором.
		if _, err := tx.ExecContext(ctx, `DELETE FROM mr_reviews WHERE author_id=?`, src); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM authors WHERE id=?`, src)
		return err
	})
}
