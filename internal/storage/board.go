package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"teampulse/internal/domain"
)

func (s *Store) LoadBoard(ctx context.Context, projectID int64) (domain.Board, error) {
	var b domain.Board
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT board_payload, board_revision FROM projects WHERE id=?`, projectID).Scan(&payload, &b.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return b, domain.ErrNotFound
	}
	if err != nil {
		return b, err
	}
	if payload == "" {
		return domain.NewBoard(), nil
	}
	if err := json.Unmarshal([]byte(payload), &b); err != nil {
		return b, fmt.Errorf("доска проекта %d: %w", projectID, err)
	}
	return b, nil
}

func (s *Store) SaveBoard(ctx context.Context, projectID int64, b domain.Board, award *domain.BoardAward, accepted *domain.AcceptedTask) error {
	payload, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE projects SET board_payload=?, board_revision=board_revision+1 WHERE id=? AND board_revision=?`,
			string(payload), projectID, b.Revision)
		if err != nil {
			return err
		}
		if err := mustAffect(result); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("%w: доска уже изменилась. Повторите действие.", domain.ErrConflict)
			}
			return err
		}
		if accepted != nil {
			_, err := tx.ExecContext(ctx, `INSERT INTO accepted_tasks
				(project_id, card_id, author_id, title, task_type, task_size, started_at, accepted_at, issue_iid)
				VALUES (?, ?, (SELECT id FROM authors WHERE project_id=? AND id=?), ?, ?, ?, ?, ?, nullif(?,0))`,
				projectID, accepted.CardID, projectID, accepted.AuthorID, accepted.Title, accepted.Type,
				accepted.Size, unixPtr(accepted.StartedAt), unix(accepted.AcceptedAt), accepted.IssueIID)
			if err != nil {
				return err
			}
		}
		if award == nil {
			return nil
		}
		result, err = tx.ExecContext(ctx, `INSERT INTO board_awards (project_id, card_id, author_id, points, title, closed_at)
			SELECT project_id, ?, id, ?, ?, ? FROM authors WHERE project_id=? AND id=?`,
			award.CardID, award.Points, award.Title, unix(award.ClosedAt), projectID, award.AuthorID)
		if err != nil {
			return err
		}
		if err := mustAffect(result); errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("%w: выберите разработчика этого проекта", domain.ErrInvalid)
		} else {
			return err
		}
	})
}

func (s *Store) ListBoardAwards(ctx context.Context, projectID int64, to *time.Time) ([]domain.BoardAward, error) {
	query := `SELECT card_id, author_id, points, title, closed_at FROM board_awards WHERE project_id=?`
	args := []any{projectID}
	if to != nil {
		query += ` AND closed_at < ?`
		args = append(args, unix(*to))
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var awards []domain.BoardAward
	for rows.Next() {
		var award domain.BoardAward
		var closedAt int64
		if err := rows.Scan(&award.CardID, &award.AuthorID, &award.Points, &award.Title, &closedAt); err != nil {
			return nil, err
		}
		award.ClosedAt = fromUnix(closedAt)
		awards = append(awards, award)
	}
	return awards, rows.Err()
}

// BoardIssues исключает принятые задачи, даже после удаления карточек.
func (s *Store) BoardIssues(ctx context.Context, projectID int64) ([]domain.Issue, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.iid,i.title,i.state,coalesce(i.assignee_id,0)
 FROM issues i LEFT JOIN accepted_tasks t ON t.project_id=i.project_id AND t.issue_iid=i.iid
 WHERE i.project_id=? AND t.card_id IS NULL ORDER BY i.iid DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var issues []domain.Issue
	for rows.Next() {
		var issue domain.Issue
		if err := rows.Scan(&issue.IID, &issue.Title, &issue.State, &issue.AssigneeID); err != nil {
			return nil, err
		}
		issues = append(issues, issue)
	}
	return issues, rows.Err()
}
