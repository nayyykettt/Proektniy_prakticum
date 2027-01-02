package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/zerocracy"
)

func scoreInvalid(message string) error { return fmt.Errorf("%w: %s", domain.ErrInvalid, message) }

// ConfigureScorePolicy captures the application's configured default. Project
// policies and accepted events reference immutable copies of their actual rules.
func (s *Store) ConfigureScorePolicy(p zerocracy.Policy) {
	b, _ := json.Marshal(p)
	s.defaultScorePolicy.Store(string(b))
}

func (s *Store) defaultScoringPayload() string {
	if p := s.defaultScorePolicy.Load(); p != nil {
		return p.(string)
	}
	b, _ := json.Marshal(zerocracy.DefaultPolicy())
	return string(b)
}

func (s *Store) currentScorePolicyVersion(ctx context.Context, tx *sql.Tx, projectID int64) (int64, error) {
	var payload string
	if err := tx.QueryRowContext(ctx, "SELECT scoring_policy FROM projects WHERE id=?", projectID).Scan(&payload); err != nil {
		return 0, err
	}
	if payload == "" {
		payload = s.defaultScoringPayload()
	}
	var version int64
	var prev string
	err := tx.QueryRowContext(ctx, "SELECT id,payload FROM score_policy_versions WHERE project_id=? ORDER BY id DESC LIMIT 1", projectID).Scan(&version, &prev)
	if err == nil && payload == prev {
		return version, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	r, err := tx.ExecContext(ctx, "INSERT INTO score_policy_versions(project_id,effective_at,payload) VALUES (?,?,?)", projectID, time.Now().Unix(), payload)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Store) saveScorePolicy(ctx context.Context, id int64, policy string) error {
	var p zerocracy.Policy
	if err := json.Unmarshal([]byte(policy), &p); err != nil {
		return scoreInvalid("не удалось прочитать правила оценки")
	}
	if err := p.Validate(); err != nil {
		return scoreInvalid(err.Error())
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		// Save the previous active policy before replacing it. No historical
		// event is recalculated or rewritten.
		if _, err := s.currentScorePolicyVersion(ctx, tx, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "UPDATE projects SET scoring_policy=? WHERE id=?", string(b), id)
		if err != nil {
			return err
		}
		if err := mustAffect(res); err != nil {
			return err
		}
		_, err = s.currentScorePolicyVersion(ctx, tx, id)
		return err
	})
}

func scoreOwner(ctx context.Context, tx *sql.Tx, projectID, userID int64) error {
	var owner int64
	err := tx.QueryRowContext(ctx, "SELECT coalesce(owner_id,0) FROM projects WHERE id=?", projectID).Scan(&owner)
	if err != nil {
		return domain.ErrNotFound
	}
	if userID == 0 || userID != owner {
		return domain.ErrNotFound
	}
	return nil
}

// acceptScoreResults records one final canonical result and its complete
// pre-approved allocation, in the same transaction as board acceptance.
func (s *Store) acceptScoreResults(ctx context.Context, tx *sql.Tx, projectID int64, events []domain.ScoreResultEvent) error {
	if len(events) == 0 || len(events) > 500 {
		return scoreInvalid("нужно распределить утверждённый бюджет")
	}
	root := events[0]
	if err := scoreOwner(ctx, tx, projectID, root.AcceptedBy); err != nil {
		return err
	}
	if root.Budget < 0 || root.Budget > 10000 {
		return scoreInvalid("некорректный бюджет результата")
	}
	if root.PolicyVersion == 0 {
		v, err := s.currentScorePolicyVersion(ctx, tx, projectID)
		if err != nil {
			return err
		}
		root.PolicyVersion = v
	}
	var version int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM score_policy_versions WHERE project_id=? AND id=?", projectID, root.PolicyVersion).Scan(&version); err != nil {
		return scoreInvalid("неизвестная версия правил")
	}
	total := 0
	parts := map[string]bool{}
	for i, e := range events {
		if e.Legacy || e.CorrectionOf != "" || !strings.HasPrefix(e.EventKey, "card:") ||
			!(strings.HasPrefix(e.ResultKey, "board:") || strings.HasPrefix(e.ResultKey, "issue:")) ||
			e.ResultKey != root.ResultKey || e.Budget != root.Budget || e.AcceptedBy != root.AcceptedBy ||
			!e.At.Equal(root.At) || e.Title == "" || e.At.IsZero() || e.Points < 0 || e.Points > e.Budget ||
			(e.PolicyVersion != 0 && e.PolicyVersion != root.PolicyVersion) ||
			strings.TrimSpace(e.Evidence) == "" || len(e.Evidence) > 16000 || len(e.Role) > 80 || parts[e.EventKey] {
			return scoreInvalid("укажите единый результат, бюджет и доказательство приёмки")
		}
		parts[e.EventKey] = true
		total += e.Points
		if e.AuthorID == 0 && e.Points > 0 {
			return scoreInvalid("выберите подтверждённого исполнителя")
		}
		if e.AuthorID != 0 {
			var verified bool
			err := tx.QueryRowContext(ctx, "SELECT name,verified FROM authors WHERE project_id=? AND id=?", projectID, e.AuthorID).Scan(&e.AuthorName, &verified)
			if err != nil || (e.Points > 0 && !verified) {
				return scoreInvalid("исполнитель должен быть подтверждён в проекте")
			}
		}
		e.AttributedAt = e.At
		e.PolicyVersion = root.PolicyVersion
		events[i] = e
	}
	if total != root.Budget {
		return scoreInvalid("распределённые баллы должны быть равны утверждённому бюджету")
	}
	// A separate canonical root is unique even when it has multiple allocations.
	if _, err := tx.ExecContext(ctx, "INSERT INTO score_results(project_id,result_key,budget) VALUES (?,?,?)", projectID, root.ResultKey, root.Budget); err != nil {
		if isUnique(err) {
			return fmt.Errorf("%w: результат уже принят", domain.ErrConflict)
		}
		return err
	}
	claimed := map[int]bool{}
	for _, e := range events {
		for _, iid := range e.PRIDs {
			if iid <= 0 {
				return scoreInvalid("некорректная ссылка на PR")
			}
			if claimed[iid] {
				continue
			}
			claimed[iid] = true
			if _, err := tx.ExecContext(ctx, "INSERT INTO score_result_prs(project_id,result_key,iid) VALUES (?,?,?)", projectID, root.ResultKey, iid); err != nil {
				if isUnique(err) {
					return fmt.Errorf("%w: PR уже учтён в другом принятом результате", domain.ErrConflict)
				}
				return err
			}
		}
	}
	for _, e := range events {
		if err := insertScoreEvent(ctx, tx, projectID, e); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) acceptScoreResult(ctx context.Context, tx *sql.Tx, projectID int64, e domain.ScoreResultEvent) error {
	return s.acceptScoreResults(ctx, tx, projectID, []domain.ScoreResultEvent{e})
}

func insertScoreEvent(ctx context.Context, tx *sql.Tx, projectID int64, e domain.ScoreResultEvent) error {
	prIDs := e.PRIDs
	if prIDs == nil {
		prIDs = []int{}
	}
	prs, err := json.Marshal(prIDs)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO score_result_events(
		project_id,event_key,result_key,title,role,author_id,author_name,points,budget,occurred_at,attributed_at,evidence,accepted_by,policy_version,correction_of,pr_ids,legacy)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,nullif(?,0),?,?,?)`,
		projectID, e.EventKey, e.ResultKey, e.Title, e.Role, e.AuthorID, e.AuthorName, e.Points, e.Budget, unix(e.At), unix(e.AttributedAt),
		e.Evidence, e.AcceptedBy, e.PolicyVersion, e.CorrectionOf, string(prs), boolInt(e.Legacy))
	if isUnique(err) {
		return fmt.Errorf("%w: результат или поправка уже учтены", domain.ErrConflict)
	}
	return err
}

const scoreEventColumns = "event_key,result_key,title,role,author_id,author_name,points,budget,occurred_at,attributed_at,evidence,accepted_by,coalesce(policy_version,0),correction_of,pr_ids,legacy"

func scanScoreEvent(row interface{ Scan(...any) error }) (domain.ScoreResultEvent, error) {
	var e domain.ScoreResultEvent
	var at, attributed int64
	var prs string
	err := row.Scan(&e.EventKey, &e.ResultKey, &e.Title, &e.Role, &e.AuthorID, &e.AuthorName, &e.Points, &e.Budget, &at, &attributed, &e.Evidence,
		&e.AcceptedBy, &e.PolicyVersion, &e.CorrectionOf, &prs, &e.Legacy)
	if err != nil {
		return e, err
	}
	e.At = fromUnix(at)
	e.AttributedAt = fromUnix(attributed)
	err = json.Unmarshal([]byte(prs), &e.PRIDs)
	return e, err
}

// ListScoreResults returns the immutable history strictly before the cutoff.
func (s *Store) ListScoreResults(ctx context.Context, projectID int64, to time.Time) ([]domain.ScoreResultEvent, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+scoreEventColumns+" FROM score_result_events WHERE project_id=? AND occurred_at<? ORDER BY occurred_at,event_key", projectID, unix(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []domain.ScoreResultEvent
	for rows.Next() {
		e, err := scanScoreEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// CorrectScoreResult appends an owner-authorized signed adjustment; it never
// replaces the acceptance or a prior adjustment. The correction counts in the
// period when it is recorded, on behalf of the original member/team.
func (s *Store) CorrectScoreResult(ctx context.Context, projectID, ownerID int64, eventKey, correctionKey string, delta int, reason string) error {
	reason = strings.TrimSpace(reason)
	if strings.TrimSpace(correctionKey) == "" || len(correctionKey) > 128 || reason == "" || len(reason) > 4000 || delta == 0 || delta < -10000 || delta > 10000 {
		return scoreInvalid("укажите ненулевую поправку и её причину")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := scoreOwner(ctx, tx, projectID, ownerID); err != nil {
			return err
		}
		e, err := scanScoreEvent(tx.QueryRowContext(ctx, "SELECT "+scoreEventColumns+" FROM score_result_events WHERE project_id=? AND event_key=? AND correction_of=''", projectID, eventKey))
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		var existing int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM score_result_events WHERE project_id=? AND event_key=?", projectID, "correction:"+correctionKey).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			return fmt.Errorf("%w: поправка уже учтена", domain.ErrConflict)
		}
		var total int
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(sum(points),0) FROM score_result_events WHERE project_id=? AND (event_key=? OR correction_of=?)", projectID, eventKey, eventKey).Scan(&total); err != nil {
			return err
		}
		if total+delta < 0 || total+delta > e.Points {
			return scoreInvalid("итог начисления должен оставаться от нуля до утверждённой доли участника")
		}
		e.EventKey = "correction:" + correctionKey
		e.CorrectionOf = eventKey
		e.Points = delta
		e.At = time.Now().UTC().Truncate(time.Second)
		e.AcceptedBy = ownerID
		e.Evidence = reason
		return insertScoreEvent(ctx, tx, projectID, e)
	})
}
