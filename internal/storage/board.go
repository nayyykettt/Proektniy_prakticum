package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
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
	return s.tx(ctx, func(tx *sql.Tx) error {
		var previousPayload string
		var revision, ownerID int64
		if err := tx.QueryRowContext(ctx, `SELECT board_payload,board_revision,coalesce(owner_id,0) FROM projects WHERE id=?`, projectID).Scan(&previousPayload, &revision, &ownerID); err != nil {
			return err
		}
		if revision != b.Revision {
			return fmt.Errorf("%w: доска уже изменилась", domain.ErrConflict)
		}
		previous := domain.NewBoard()
		if previousPayload != "" {
			if err := json.Unmarshal([]byte(previousPayload), &previous); err != nil {
				return err
			}
		}
		if err := s.auditBoardPlan(ctx, tx, projectID, ownerID, &previous, &b); err != nil {
			return err
		}
		if accepted != nil {
			if err := s.recordBoardResult(ctx, tx, projectID, ownerID, &previous, &b, award, accepted); err != nil {
				return err
			}
		} else if award != nil {
			return fmt.Errorf("%w: начисление без подтверждённого результата", domain.ErrInvalid)
		}
		payload, err := json.Marshal(b)
		if err != nil {
			return err
		}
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

// auditBoardPlan records new proposals and confirmations, never historical assumptions.
func (s *Store) auditBoardPlan(ctx context.Context, tx *sql.Tx, projectID, ownerID int64, previous, current *domain.Board) error {
	for i := range current.Columns {
		for j := range current.Columns[i].Cards {
			c := &current.Columns[i].Cards[j]
			old := previous.Card(c.ID)
			if c.IsSubtask() {
				root := current.Card(c.RootID())
				if root == nil || root.IsSubtask() || c.IssueIID != 0 {
					return fmt.Errorf("%w: неверная подзадача результата", domain.ErrInvalid)
				}
			}
			if c.IsSubtask() && old == nil {
				root := previous.Card(c.RootID())
				if root != nil && root.PlanApprovedAt != nil && c.Points != 0 {
					return fmt.Errorf("%w: новую долю утверждённого результата оформите отдельно", domain.ErrInvalid)
				}
			}
			if old != nil && old.RootID() != c.RootID() {
				return fmt.Errorf("%w: нельзя переносить задачу между результатами", domain.ErrInvalid)
			}
			if old != nil && old.Closed && !c.Closed {
				return fmt.Errorf("%w: принятый результат нельзя открыть повторно", domain.ErrConflict)
			}
			if c.PlanApprovedAt == nil {
				if old != nil && old.PlanApprovedAt != nil {
					return domain.ErrConflict
				}
				continue
			}
			if c.PlanApprovedBy <= 0 || c.PlanApprovedBy != ownerID || c.PlanVersion <= 0 {
				return fmt.Errorf("%w: план утверждает только владелец", domain.ErrInvalid)
			}
			kind := ""
			actor, at := c.PlanApprovedBy, *c.PlanApprovedAt
			if old == nil || old.PlanApprovedAt == nil {
				if c.PlanVersion != 1 {
					return domain.ErrInvalid
				}
				v, err := s.currentScorePolicyVersion(ctx, tx, projectID)
				if err != nil {
					return err
				}
				c.PlanPolicyVersion = v
				kind = "approved"
			} else {
				if c.PlanPolicyVersion != old.PlanPolicyVersion {
					return domain.ErrConflict
				}
				if c.PlanVersion == old.PlanVersion {
					if c.Points != old.Points || c.AssigneeID != old.AssigneeID || c.IssueIID != old.IssueIID || c.CreditRole != old.CreditRole || !c.PlanApprovedAt.Equal(*old.PlanApprovedAt) {
						return domain.ErrConflict
					}
				} else if c.PlanVersion == old.PlanVersion+1 && old.PendingPlan != nil && c.PendingPlan == nil &&
					c.Points == old.PendingPlan.Points && c.AssigneeID == old.PendingPlan.AssigneeID && c.PlanReason == old.PendingPlan.Reason && c.IssueIID == old.IssueIID && c.CreditRole == old.CreditRole {
					kind = "confirmed"
				} else {
					return domain.ErrConflict
				}
				if old.PendingPlan != nil && c.PendingPlan == nil && c.PlanVersion == old.PlanVersion {
					if c.PlanRejectedAt == nil || c.PlanRejectedBy != ownerID || !reflect.DeepEqual(c.RejectedPlan, old.PendingPlan) {
						return domain.ErrConflict
					}
					kind, actor, at = "rejected", c.PlanRejectedBy, *c.PlanRejectedAt
				}
				if c.PendingPlan != nil && !reflect.DeepEqual(c.PendingPlan, old.PendingPlan) {
					if old.PendingPlan != nil || c.PendingPlan.ProposedBy != ownerID || c.PendingPlan.Reason == "" {
						return domain.ErrInvalid
					}
					kind, actor, at = "proposed", c.PendingPlan.ProposedBy, c.PendingPlan.ProposedAt
				}
			}
			if kind != "" {
				payload, err := json.Marshal(c)
				if err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, `INSERT INTO board_plan_audit(project_id,card_id,board_revision,event_kind,plan_version,actor_id,occurred_at,payload) VALUES(?,?,?,?,?,?,?,?)`, projectID, c.ID, current.Revision+1, kind, c.PlanVersion, actor, unix(at), string(payload)); err != nil {
					return err
				}
			}
		}
	}
	for _, col := range current.Columns {
		for _, root := range col.Cards {
			if root.IsSubtask() {
				continue
			}
			total := 0
			for _, children := range current.Columns {
				for _, child := range children.Cards {
					if child.IsSubtask() && child.RootID() == root.ID {
						total += child.Points
					}
				}
			}
			if total > root.Points {
				return fmt.Errorf("%w: доли подзадач превышают общий бюджет результата", domain.ErrInvalid)
			}
		}
	}
	for _, col := range previous.Columns {
		for _, old := range col.Cards {
			if old.PlanApprovedAt != nil && !old.Closed && current.Card(old.ID) == nil {
				return fmt.Errorf("%w: утверждённую задачу нельзя удалить без завершения", domain.ErrConflict)
			}
		}
	}
	return nil
}

func (s *Store) recordBoardResult(ctx context.Context, tx *sql.Tx, projectID, ownerID int64, previous, current *domain.Board, award *domain.BoardAward, accepted *domain.AcceptedTask) error {
	c := current.Card(accepted.CardID)
	old := previous.Card(accepted.CardID)
	if c == nil || old == nil || old.Closed || !c.Closed || c.IsSubtask() || c.PlanApprovedAt == nil || c.PlanApprovedAt.After(accepted.AcceptedAt) || c.PendingPlan != nil || c.Acceptance == nil || c.Acceptance.AcceptedBy != ownerID || c.AssigneeID != accepted.AuthorID || c.IssueIID != accepted.IssueIID || c.Title != accepted.Title {
		return fmt.Errorf("%w: приёмка не совпадает с утверждённым результатом", domain.ErrInvalid)
	}
	remaining := c.Points
	var children []domain.BoardCard
	for _, col := range current.Columns {
		for _, child := range col.Cards {
			if !child.IsSubtask() || child.RootID() != c.ID {
				continue
			}
			if !child.Closed || child.Acceptance == nil || child.Acceptance.AcceptedBy != ownerID || child.PlanApprovedAt == nil {
				return domain.ErrInvalid
			}
			remaining -= child.Points
			children = append(children, child)
		}
	}
	if remaining < 0 || (award == nil) != (remaining == 0) || (award != nil && (award.CardID != c.ID || award.Points != remaining || award.AuthorID != c.AssigneeID || !award.ClosedAt.Equal(accepted.AcceptedAt))) {
		return domain.ErrInvalid
	}
	proof := *c.Acceptance
	evidence, iid, err := proof.Normalize(*c)
	if err != nil {
		return err
	}
	result := fmt.Sprintf("board:%d", c.ID)
	var prIDs []int
	switch proof.Kind {
	case "issue":
		result = evidence
		var exists int
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues WHERE project_id=? AND iid=? AND closed_at IS NOT NULL AND closed_at<=?`, projectID, iid, unix(accepted.AcceptedAt)).Scan(&exists)
		if err != nil {
			return err
		}
		if exists != 1 {
			return fmt.Errorf("%w: связанная задача ещё не закрыта в источнике", domain.ErrInvalid)
		}
	case "pr":
		if err := s.verifyBoardPREvidence(ctx, tx, projectID, iid, accepted.AcceptedAt); err != nil {
			return err
		}
		prIDs = []int{int(iid)}
	}
	linked, err := proof.LinkedPRIDs()
	if err != nil {
		return err
	}
	for _, iid := range linked {
		if slices.Contains(prIDs, iid) {
			continue
		}
		if err := s.verifyBoardPREvidence(ctx, tx, projectID, int64(iid), accepted.AcceptedAt); err != nil {
			return err
		}
		prIDs = append(prIDs, iid)
	}
	var duplicates int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_result_evidence WHERE project_id=? AND (result_key=? OR evidence_key=?)`, projectID, result, evidence).Scan(&duplicates); err != nil {
		return err
	}
	if duplicates != 0 {
		return fmt.Errorf("%w: этот результат уже принят", domain.ErrConflict)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO board_result_evidence (project_id,card_id,result_key,evidence_key,evidence_note,accepted_by,accepted_at,plan_version,policy_version,recipient_id,budget) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, projectID, c.ID, result, evidence, proof.Note, ownerID, unix(accepted.AcceptedAt), c.PlanVersion, c.PlanPolicyVersion, c.AssigneeID, c.Points); err != nil {
		return err
	}
	var allocations []domain.ScoreResultEvent
	record := func(card domain.BoardCard, points int, ids []int) {
		note := evidence + "\n" + proof.Note
		if card.IsSubtask() && card.Acceptance != nil {
			note += "\nДоля: " + card.Acceptance.Note
		}
		allocations = append(allocations, domain.ScoreResultEvent{EventKey: fmt.Sprintf("card:%d", card.ID), ResultKey: result, AuthorID: card.AssigneeID, Title: card.Title, Points: points, Budget: c.Points, At: accepted.AcceptedAt, Evidence: note, AcceptedBy: ownerID, PolicyVersion: c.PlanPolicyVersion, PRIDs: ids, Role: card.AwardRole()})
	}
	record(*c, remaining, prIDs)
	for _, child := range children {
		if child.Points == 0 {
			continue
		}
		record(child, child.Points, nil)
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_awards(project_id,card_id,author_id,points,title,closed_at) VALUES(?,?,?,?,?,?)`, projectID, child.ID, child.AssigneeID, child.Points, child.Title, unix(accepted.AcceptedAt)); err != nil {
			return err
		}
	}
	return s.acceptScoreResults(ctx, tx, projectID, allocations)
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
	rows, err := s.db.QueryContext(ctx, `SELECT i.iid,i.title,i.state,coalesce(i.assignee_id,0),i.labels
 FROM issues i LEFT JOIN accepted_tasks t ON t.project_id=i.project_id AND t.issue_iid=i.iid
 WHERE i.project_id=? AND t.card_id IS NULL ORDER BY i.iid DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var issues []domain.Issue
	for rows.Next() {
		var issue domain.Issue
		var labels string
		if err := rows.Scan(&issue.IID, &issue.Title, &issue.State, &issue.AssigneeID, &labels); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(labels), &issue.Labels); err != nil {
			return nil, err
		}
		issues = append(issues, issue)
	}
	return issues, rows.Err()
}
