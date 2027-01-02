package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"teampulse/internal/domain"
	"teampulse/internal/metrics"
	"time"
)

func scanProviderReview(rows *sql.Rows) (int, domain.Review, error) {
	var iid int
	var r domain.Review
	var paths string
	var at int64
	err := rows.Scan(&iid, &r.EventKey, &r.AuthorID, &r.ProviderActorID, &r.Kind, &r.Revision, &paths, &at)
	if err == nil {
		err = json.Unmarshal([]byte(paths), &r.Paths)
	}
	r.At = fromUnix(at)
	return iid, r, err
}

// Board acceptance may reference a merged PR, but not a mere status,
// commentary, dismissed review, or approval of a former revision.
func (s *Store) verifyBoardPREvidence(ctx context.Context, tx *sql.Tx, projectID int64, iid int64, at time.Time) error {
	m := domain.MergeRequest{IID: int(iid), ProjectID: projectID}
	var created int64
	var merged sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT author_id,created_at,merged_at,reviews_complete,head_revision,provider_bot,provider_author_id
       FROM merge_requests WHERE project_id=? AND iid=?`, projectID, iid).Scan(&m.AuthorID, &created, &merged, &m.ReviewsComplete, &m.HeadRevision, &m.ProviderBot, &m.ProviderAuthorID)
	if err == sql.ErrNoRows {
		return fmt.Errorf("%w: PR не синхронизирован", domain.ErrInvalid)
	}
	if err != nil {
		return err
	}
	m.CreatedAt = fromUnix(created)
	m.MergedAt = fromNull(merged)
	rows, err := tx.QueryContext(ctx, `SELECT e.iid,e.event_key,e.author_id,e.provider_actor_id,e.kind,e.revision,e.paths,e.at
      FROM mr_review_events e WHERE e.project_id=? AND e.iid=? ORDER BY e.at,e.rowid`, projectID, iid)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		_, r, err := scanProviderReview(rows)
		if err != nil {
			return err
		}
		m.Reviews = append(m.Reviews, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	kept := m.Reviews[:0]
	for _, r := range m.Reviews {
		var a domain.Author
		if err := tx.QueryRowContext(ctx, `SELECT name,email,login,verification_source FROM authors WHERE id=? AND project_id=?`, r.AuthorID, projectID).Scan(&a.Name, &a.Email, &a.Login, &a.VerificationSource); err != nil {
			return err
		}
		if !metrics.IsBot(a) {
			kept = append(kept, r)
		}
	}
	m.Reviews = kept
	if !m.IndependentApproval(at) {
		return fmt.Errorf("%w: нет подтверждённого независимого одобрения последней версии PR до слияния", domain.ErrInvalid)
	}
	return nil
}
