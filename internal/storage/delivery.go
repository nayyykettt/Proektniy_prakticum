package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"teampulse/internal/domain"
)

func (s *Store) LoadDelivery(ctx context.Context, projectID int64) (domain.DeliveryData, error) {
	return s.LoadDeliveryWindow(ctx, projectID, domain.Period{To: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)})
}

// LoadDeliveryWindow отбирает когорты по дате приёмки, готовности или выпуска.
// Ответы и инциденты могут поступать уже после конца выбранного периода.
func (s *Store) LoadDeliveryWindow(ctx context.Context, projectID int64, p domain.Period) (domain.DeliveryData, error) {
	var d domain.DeliveryData
	var tracked int64
	if err := s.db.QueryRowContext(ctx, `SELECT max(created_at, delivery_tracking_at) FROM projects WHERE id=?`, projectID).Scan(&tracked); err != nil {
		return d, err
	}
	d.TrackedFrom = fromUnix(tracked)
	tasks, err := s.loadAcceptedTasks(ctx, projectID, p)
	if err != nil {
		return d, err
	}
	d.Tasks = tasks
	d.Reviews, err = s.loadDeliveryReviews(ctx, projectID, p)
	if err != nil {
		return d, err
	}
	d.Changes, err = s.loadReleasedChanges(ctx, projectID, p)
	return d, err
}

func (s *Store) loadAcceptedTasks(ctx context.Context, projectID int64, p domain.Period) ([]domain.AcceptedTask, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.card_id,coalesce(t.issue_iid,0), coalesce(t.author_id, 0), t.title, t.task_type,
		t.task_size, t.started_at, t.accepted_at, t.effort_verified_at, w.author_id, w.started_at, w.ended_at
		FROM accepted_tasks t LEFT JOIN task_work w USING (project_id, card_id)
		WHERE t.project_id=? AND t.accepted_at>=? AND t.accepted_at<? ORDER BY t.accepted_at DESC, t.card_id DESC, w.author_id, w.started_at, w.ended_at`, projectID, unix(p.From), unix(p.To))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []domain.AcceptedTask
	for rows.Next() {
		var task domain.AcceptedTask
		var accepted int64
		var started, verified, worker, workStart, workEnd sql.NullInt64
		if err := rows.Scan(&task.CardID, &task.IssueIID, &task.AuthorID, &task.Title, &task.Type, &task.Size, &started,
			&accepted, &verified, &worker, &workStart, &workEnd); err != nil {
			return nil, err
		}
		if len(tasks) == 0 || tasks[len(tasks)-1].CardID != task.CardID {
			task.AcceptedAt, task.StartedAt, task.EffortVerifiedAt = fromUnix(accepted), fromNull(started), fromNull(verified)
			tasks = append(tasks, task)
		}
		if worker.Valid {
			last := &tasks[len(tasks)-1]
			last.Work = append(last.Work, domain.TaskWork{
				AuthorID: worker.Int64, StartedAt: fromUnix(workStart.Int64), EndedAt: fromUnix(workEnd.Int64),
			})
		}
	}
	return tasks, rows.Err()
}

func (s *Store) loadDeliveryReviews(ctx context.Context, projectID int64, p domain.Period) ([]domain.DeliveryReview, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ref, coalesce(author_id, 0), ready_at, reviewed_at,
		coalesce(reviewer_id, 0) FROM delivery_reviews WHERE project_id=? AND ready_at>=? AND ready_at<? ORDER BY ready_at DESC, ref`, projectID, unix(p.From), unix(p.To))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reviews []domain.DeliveryReview
	for rows.Next() {
		var review domain.DeliveryReview
		var ready int64
		var reviewed sql.NullInt64
		if err := rows.Scan(&review.Ref, &review.AuthorID, &ready, &reviewed, &review.ReviewerID); err != nil {
			return nil, err
		}
		review.ReadyAt, review.ReviewedAt = fromUnix(ready), fromNull(reviewed)
		reviews = append(reviews, review)
	}
	return reviews, rows.Err()
}

func (s *Store) loadReleasedChanges(ctx context.Context, projectID int64, p domain.Period) ([]domain.ReleasedChange, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.ref, coalesce(c.author_id, 0), c.released_at, c.incident_at,
 c.incident_kind,c.evidence,coalesce(r.reviewer_id,0), coalesce(g.message,'')
 FROM released_changes c LEFT JOIN commits g ON g.project_id=c.project_id AND g.sha=c.ref LEFT JOIN delivery_reviews r
 ON r.project_id=c.project_id AND r.ref=c.ref AND r.author_id=c.author_id
 AND r.reviewed_at BETWEEN r.ready_at AND c.released_at
 WHERE c.project_id=? AND c.released_at>=? AND c.released_at<? ORDER BY c.released_at DESC, c.ref`, projectID, unix(p.From), unix(p.To))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []domain.ReleasedChange
	for rows.Next() {
		var change domain.ReleasedChange
		var released int64
		var incident sql.NullInt64
		var evidence []byte
		var message string
		if err := rows.Scan(&change.Ref, &change.AuthorID, &released, &incident, &change.IncidentKind, &evidence, &change.PreReleaseReviewerID, &message); err != nil {
			return nil, err
		}
		change.GitMode = domain.GitMode(message)
		if len(evidence) > 0 {
			if err := json.Unmarshal(evidence, &change.Evidence); err != nil {
				return nil, err
			}
		}
		change.ReleasedAt, change.IncidentAt = fromUnix(released), fromNull(incident)
		changes = append(changes, change)
	}
	return changes, rows.Err()
}

func (s *Store) SaveDeliveryReview(ctx context.Context, projectID int64, r domain.DeliveryReview) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO delivery_reviews
		(project_id, ref, author_id, ready_at, reviewed_at, reviewer_id)
		VALUES (?, ?, nullif(?,0), ?, ?, nullif(?,0))
		ON CONFLICT (project_id, ref) DO UPDATE SET author_id=excluded.author_id,
		ready_at=excluded.ready_at, reviewed_at=excluded.reviewed_at, reviewer_id=excluded.reviewer_id`,
		projectID, r.Ref, r.AuthorID, unix(r.ReadyAt), unixPtr(r.ReviewedAt), r.ReviewerID)
	return err
}

func (s *Store) SaveReleasedChange(ctx context.Context, projectID int64, c domain.ReleasedChange) error {
	var evidence any
	if c.Evidence != nil {
		if !c.Evidence.Valid() {
			return domain.ErrInvalid
		}
		raw, err := json.Marshal(c.Evidence)
		if err != nil {
			return err
		}
		evidence = string(raw)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO released_changes
		(project_id, ref, author_id, released_at, incident_at, incident_kind,evidence)
 VALUES (?, ?, nullif(?,0), ?, ?, ?,?)
		ON CONFLICT (project_id, ref) DO UPDATE SET author_id=excluded.author_id,
		released_at=excluded.released_at, incident_at=excluded.incident_at, incident_kind=excluded.incident_kind,
 evidence=coalesce(excluded.evidence,released_changes.evidence)`,
		projectID, c.Ref, c.AuthorID, unix(c.ReleasedAt), unixPtr(c.IncidentAt), c.IncidentKind, evidence)
	return err
}

func (s *Store) ChangeTaskWork(ctx context.Context, projectID, cardID int64, work domain.TaskWork, remove bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var result sql.Result
		var err error
		if remove {
			result, err = tx.ExecContext(ctx, `DELETE FROM task_work
				WHERE project_id=? AND card_id=? AND author_id=? AND started_at=? AND ended_at=?`,
				projectID, cardID, work.AuthorID, unix(work.StartedAt), unix(work.EndedAt))
		} else {
			result, err = tx.ExecContext(ctx, `INSERT INTO task_work (project_id, card_id, author_id, started_at, ended_at)
				SELECT project_id, card_id, ?, ?, ? FROM accepted_tasks WHERE project_id=? AND card_id=? AND accepted_at>=?
				ON CONFLICT DO NOTHING`, work.AuthorID, unix(work.StartedAt), unix(work.EndedAt),
				projectID, cardID, unix(work.EndedAt))
		}
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE accepted_tasks SET effort_verified_at=NULL WHERE project_id=? AND card_id=?`, projectID, cardID)
		return err
	})
}

func (s *Store) VerifyTaskWork(ctx context.Context, projectID, cardID int64, verifiedAt *time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE accepted_tasks SET effort_verified_at=? WHERE project_id=? AND card_id=?
		AND (? IS NULL OR EXISTS (SELECT 1 FROM task_work WHERE project_id=? AND card_id=?))`,
		unixPtr(verifiedAt), projectID, cardID, unixPtr(verifiedAt), projectID, cardID)
	if err != nil {
		return err
	}
	return mustAffect(result)
}

func (s *Store) DeleteDeliveryEntry(ctx context.Context, projectID int64, ref string, review bool) error {
	if review {
		_, err := s.db.ExecContext(ctx, `DELETE FROM delivery_reviews WHERE project_id=? AND ref=?`, projectID, ref)
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM released_changes WHERE project_id=? AND ref=?`, projectID, ref)
	return err
}

// Acceptance возвращает данные приёмки даже после удаления карточки с доски.
func (s *Store) Acceptance(ctx context.Context, projectID, cardID int64) (*domain.AcceptedTask, error) {
	var author, at int64
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(author_id,0),accepted_at FROM accepted_tasks WHERE project_id=? AND card_id=?`, projectID, cardID).Scan(&author, &at)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &domain.AcceptedTask{CardID: cardID, AuthorID: author, AcceptedAt: fromUnix(at)}, nil
}
