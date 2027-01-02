package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"teampulse/internal/domain"
	"teampulse/internal/metrics"
)

const commitBatch = 500

// UserCommitWeeks считает обычные коммиты сразу для всех проектов владельца.
// Начало периода — понедельник в UTC, как и на графике в обзоре проекта.
func (s *Store) UserCommitWeeks(ctx context.Context, ownerID int64, start time.Time, weeks int) (map[int64][]int, error) {
	start = start.UTC()
	rows, err := s.db.QueryContext(ctx, `SELECT c.project_id, (c.authored_at - ?) / 604800 AS week, COUNT(*), a.name, a.email, a.login, a.verification_source
		FROM projects p JOIN commits c ON c.project_id = p.id JOIN authors a ON c.author_id = a.id AND a.project_id = c.project_id
		WHERE p.owner_id = ? AND c.is_merge = 0 AND c.authored_at >= ? AND c.authored_at < ?
		GROUP BY c.project_id, week, a.id`, unix(start), ownerID, unix(start), unix(start.AddDate(0, 0, 7*weeks)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]int)
	for rows.Next() {
		var id int64
		var week, count int
		var au domain.Author
		if err := rows.Scan(&id, &week, &count, &au.Name, &au.Email, &au.Login, &au.VerificationSource); err != nil {
			return nil, err
		}
		if metrics.IsBot(au) || week < 0 || week >= weeks {
			continue
		}
		if out[id] == nil {
			out[id] = make([]int, weeks)
		}
		out[id][week] += count
	}
	return out, rows.Err()
}

// LastCommitDates возвращает даты последних обычных коммитов по авторам без ограничения периодом.
func (s *Store) LastCommitDates(ctx context.Context, projectID int64) (map[int64]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT author_id, MAX(authored_at) FROM commits
		WHERE project_id=? AND is_merge=0 GROUP BY author_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]time.Time{}
	for rows.Next() {
		var id, at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = fromUnix(at)
	}
	return out, rows.Err()
}

// KnownSHAs возвращает множество уже загруженных коммитов (для инкрементальной синхронизации).
func (s *Store) KnownSHAs(ctx context.Context, projectID int64) (map[string]bool, error) {
	return s.commitIndex(ctx, projectID, false)
}

// SyncIndex возвращает false для старых SHA, требующих однократного обновления путей.
func (s *Store) SyncIndex(ctx context.Context, projectID int64) (map[string]bool, error) {
	return s.commitIndex(ctx, projectID, true)
}

func (s *Store) commitIndex(ctx context.Context, projectID int64, checkPaths bool) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT sha,paths_indexed FROM commits WHERE project_id=?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var sha string
		var indexed bool
		if err := rows.Scan(&sha, &indexed); err != nil {
			return nil, err
		}
		out[sha] = !checkPaths || indexed
	}
	return out, rows.Err()
}

// SaveCommits сохраняет коммиты с файлами пачками; повторы игнорируются.
func (s *Store) SaveCommits(ctx context.Context, projectID int64, commits []domain.Commit) error {
	return s.SyncCommits(ctx, projectID, commits, nil)
}

// SyncCommits применяет смену истории атомарно. Удаляем только данные
// коммитов, оставляя авторов, ручные назначения и архивные отчёты.
func (s *Store) SyncCommits(ctx context.Context, projectID int64, commits []domain.Commit, unreachable map[string]bool) error {
	if len(unreachable) > 0 {
		return s.tx(ctx, func(tx *sql.Tx) error {
			for sha := range unreachable {
				if _, err := tx.ExecContext(ctx, `DELETE FROM file_changes WHERE project_id=? AND sha=?`, projectID, sha); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM commits WHERE project_id=? AND sha=?`, projectID, sha); err != nil {
					return err
				}
			}
			return saveCommits(ctx, tx, projectID, commits)
		})
	}
	for start := 0; start < len(commits); start += commitBatch {
		batch := commits[start:min(start+commitBatch, len(commits))]
		if err := s.tx(ctx, func(tx *sql.Tx) error { return saveCommits(ctx, tx, projectID, batch) }); err != nil {
			return err
		}
	}
	return nil
}

func saveCommits(ctx context.Context, tx *sql.Tx, projectID int64, commits []domain.Commit) error {
	for i := range commits {
		c := &commits[i]
		if c.RefreshPaths {
			// Не меняем авторов и ручные объединения при обновлении старого индекса.
			if _, err := tx.ExecContext(ctx, `UPDATE commits SET paths_indexed=1, additions=?,deletions=?,files_changed=? WHERE project_id=? AND sha=?`, c.Additions, c.Deletions, c.FilesChanged, projectID, c.SHA); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM file_changes WHERE project_id=? AND sha=?`, projectID, c.SHA); err != nil {
				return err
			}
		} else {
			id, err := resolveAuthor(ctx, tx, projectID, c.AuthorName, c.AuthorEmail, "")
			if err != nil {
				return err
			}
			c.AuthorID = id
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO commits
					(project_id, sha, author_id, authored_at, tz_offset, message, is_merge, additions, deletions, files_changed,paths_indexed)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?,1)`,
				projectID, c.SHA, id, unix(c.AuthoredAt), c.TZOffset, c.Message, boolInt(c.IsMerge),
				c.Additions, c.Deletions, c.FilesChanged)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}
		}
		for _, f := range c.Files {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO file_changes
						(project_id, sha, path, additions, deletions, is_test, excluded,previous_path,change_kind,binary_file) VALUES (?, ?, ?, ?, ?, ?, ?,?,?,?)`,
				projectID, c.SHA, f.Path, f.Additions, f.Deletions, boolInt(f.IsTest), boolInt(f.Excluded), f.PreviousPath, f.Kind, f.Binary); err != nil {
				return err
			}
		}
	}
	return nil
}

// SaveMergeRequests добавляет или обновляет MR вместе с ревью.
func (s *Store) SaveMergeRequests(ctx context.Context, projectID int64, mrs []domain.MergeRequest) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return saveMergeRequests(ctx, tx, projectID, mrs) })
}
func saveMergeRequests(ctx context.Context, tx *sql.Tx, projectID int64, mrs []domain.MergeRequest) error {
	for _, mr := range mrs {
		aid, err := resolveProviderAuthor(ctx, tx, projectID, mr.AuthorName, mr.AuthorLogin, mr.ProviderBot)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO merge_requests
				(project_id, iid, title, author_id, state, created_at, merged_at, closed_at, first_review_at, additions, deletions, comments, reviews_complete,head_revision,provider_bot,provider_author_id)
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(project_id, iid) DO UPDATE SET title=excluded.title, author_id=excluded.author_id,
					state=excluded.state, merged_at=excluded.merged_at, closed_at=excluded.closed_at,
					first_review_at=excluded.first_review_at, additions=excluded.additions,
					deletions=excluded.deletions, comments=excluded.comments, reviews_complete=excluded.reviews_complete,
                head_revision=excluded.head_revision,provider_bot=excluded.provider_bot,provider_author_id=excluded.provider_author_id`,
			projectID, mr.IID, mr.Title, aid, mr.State, unix(mr.CreatedAt), unixPtr(mr.MergedAt), unixPtr(mr.ClosedAt),
			unixPtr(mr.FirstReviewAt), mr.Additions, mr.Deletions, mr.Comments, mr.ReviewsComplete, mr.HeadRevision, mr.ProviderBot, mr.ProviderAuthorID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM mr_reviews WHERE project_id=? AND iid=?`, projectID, mr.IID); err != nil {
			return err
		}
		if mr.ReviewsComplete {
			if _, err := tx.ExecContext(ctx, `DELETE FROM mr_review_events WHERE project_id=? AND iid=?`, projectID, mr.IID); err != nil {
				return err
			}
		}
		for _, r := range mr.Reviews {
			rid, err := resolveProviderAuthor(ctx, tx, projectID, r.AuthorName, r.AuthorLogin, false)
			if err != nil {
				return err
			}
			if rid == aid {
				continue // автор не ревьюит сам себя
			}
			if r.EventKey != "" && (r.Kind == "approved" || r.Kind == "changes" || r.Kind == "dismissed") {
				paths, err := json.Marshal(r.Paths)
				if err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO mr_review_events
                    (project_id,iid,event_key,author_id,provider_actor_id,kind,revision,paths,at) VALUES (?,?,?,?,?,?,?,?,?)`,
					projectID, mr.IID, r.EventKey, rid, r.ProviderActorID, r.Kind, r.Revision, string(paths), unix(r.At)); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO mr_reviews(project_id, iid, author_id, at, comments) VALUES (?, ?, ?, ?, ?)
					ON CONFLICT(project_id, iid, author_id) DO UPDATE SET comments=comments+excluded.comments, at=MIN(at, excluded.at)`,
				projectID, mr.IID, rid, unix(r.At), r.Comments); err != nil {
				return err
			}
		}
	}
	return nil
}

// SaveIssues добавляет или обновляет задачи.
func (s *Store) SaveIssues(ctx context.Context, projectID int64, issues []domain.Issue) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, is := range issues {
			var assignee any
			if is.AssigneeLogin != "" || is.AssigneeName != "" {
				id, err := resolveProviderAuthor(ctx, tx, projectID, is.AssigneeName, is.AssigneeLogin, is.AssigneeBot)
				if err != nil {
					return err
				}
				assignee = id
			}
			labels, _ := json.Marshal(nonNil(is.Labels))
			_, err := tx.ExecContext(ctx, `INSERT INTO issues
				(project_id, iid, title, labels, state, author_login, assignee_id, created_at, closed_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(project_id, iid) DO UPDATE SET title=excluded.title, labels=excluded.labels,
					state=excluded.state, assignee_id=excluded.assignee_id, closed_at=excluded.closed_at,
                    auto_assignment=CASE WHEN excluded.assignee_id IS NULL THEN issues.auto_assignment ELSE '' END`,
				projectID, is.IID, is.Title, string(labels), is.State, is.AuthorLogin, assignee, unix(is.CreatedAt), unixPtr(is.ClosedAt))
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// LoadDataset загружает всю активность проекта до момента `to`.
// История до начала периода нужна для владения кодом (bus factor) и rework.
func (s *Store) LoadDataset(ctx context.Context, projectID int64, to time.Time) (*domain.Dataset, error) {
	return s.LoadWindow(ctx, projectID, time.Time{}, to, false)
}

// LoadWindow ограничивает подробную историю Git. Для bus factor добавляем
// суммы прошлых правок только по путям, которые встречаются в окне.
func (s *Store) LoadWindow(ctx context.Context, projectID int64, from, to time.Time, ownership bool) (*domain.Dataset, error) {
	ds := &domain.Dataset{Authors: map[int64]domain.Author{}}
	authors, err := s.ListAuthors(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, a := range authors {
		ds.Authors[a.ID] = a
	}
	history, err := s.readHistory(ctx, projectID, from, to, ownership)
	if err != nil {
		return nil, err
	}
	ds.Commits, ds.EarlierChanges = history.commits, history.earlier
	if ds.MergeRequests, err = s.loadMRs(ctx, projectID, to); err != nil {
		return nil, err
	}
	if ds.Issues, err = s.loadIssues(ctx, projectID, to); err != nil {
		return nil, err
	}
	if ds.BoardAwards, err = s.ListBoardAwards(ctx, projectID, &to); err != nil {
		return nil, err
	}
	if ds.ScoreResultEvents, err = s.ListScoreResults(ctx, projectID, to); err != nil {
		return nil, err
	}
	ds.ScoreLedgerLoaded = true
	return ds, nil
}

type gitHistory struct {
	commits []domain.Commit
	earlier []domain.FileTotal
}

// Combine only overlapping reads. Callers may filter, sort or edit their own
// slices. No result is retained after the in-flight query completes.
func (s *Store) readHistory(ctx context.Context, id int64, from, to time.Time, ownership bool) (gitHistory, error) {
	for {
		if err := ctx.Err(); err != nil {
			return gitHistory{}, err
		}
		key := fmt.Sprintf("%d/%d/%d/%t/%d", id, unix(from), unix(to), ownership, s.writeEpoch.Load())
		ch := s.historyReads.DoChan(key, func() (any, error) {
			tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				return nil, err
			}
			defer tx.Rollback()
			h := gitHistory{}
			h.commits, err = loadCommits(ctx, tx, id, from, to)
			if err == nil && ownership && !from.IsZero() {
				h.earlier, err = earlierChanges(ctx, tx, id, from, h.commits)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return h, err
		})
		select {
		case <-ctx.Done():
			return gitHistory{}, ctx.Err()
		case result := <-ch:
			if result.Err != nil {
				// If the initiating request was cancelled, remaining callers retry
				// against their own deadline.
				if result.Shared && (errors.Is(result.Err, context.Canceled) || errors.Is(result.Err, context.DeadlineExceeded)) {
					continue
				}
				return gitHistory{}, result.Err
			}
			h := result.Val.(gitHistory)
			if result.Shared {
				h.commits = slices.Clone(h.commits)
				for i := range h.commits {
					h.commits[i].Files = slices.Clone(h.commits[i].Files)
				}
				h.earlier = slices.Clone(h.earlier)
			}
			return h, nil
		}
	}
}

const earlierChangesSQL = `SELECT f.path,c.author_id,sum(f.additions+f.deletions)
        FROM commits c CROSS JOIN file_changes f USING(project_id,sha)
        WHERE c.project_id=? AND c.authored_at<? AND c.is_merge=0 AND f.excluded=0
        GROUP BY f.path,c.author_id`

func earlierChanges(ctx context.Context, tx *sql.Tx, id int64, from time.Time, commits []domain.Commit) ([]domain.FileTotal, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	var earlier bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM commits WHERE project_id=? AND authored_at<?)`, id, unix(from)).Scan(&earlier); err != nil {
		return nil, err
	}
	if !earlier {
		return nil, nil
	}
	paths := map[string]bool{}
	for _, c := range commits {
		for _, f := range c.Files {
			if !f.Excluded {
				paths[f.Path] = true
			}
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	// Один обход ранних коммитов по времени и правок по SHA. Фильтруем
	// агрегаты в Go, чтобы SQLite не повторяла обход для каждого пути.
	rows, err := tx.QueryContext(ctx, earlierChangesSQL, id, unix(from))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var totals []domain.FileTotal
	for rows.Next() {
		var v domain.FileTotal
		if err := rows.Scan(&v.Path, &v.AuthorID, &v.Lines); err != nil {
			return nil, err
		}
		if paths[v.Path] {
			totals = append(totals, v)
		}
	}
	return totals, rows.Err()
}

func loadCommits(ctx context.Context, tx *sql.Tx, projectID int64, from, to time.Time) ([]domain.Commit, error) {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM commits WHERE project_id=? AND authored_at>=? AND authored_at<?", projectID, unix(from), unix(to)).Scan(&count); err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT sha, author_id, authored_at, tz_offset, message, is_merge,
		additions, deletions, files_changed FROM commits WHERE project_id=? AND authored_at >= ? AND authored_at < ? ORDER BY authored_at, sha`,
		projectID, unix(from), unix(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	commits := make([]domain.Commit, 0, count)
	idx := make(map[string]int, count)
	for rows.Next() {
		var c domain.Commit
		var at int64
		if err := rows.Scan(&c.SHA, &c.AuthorID, &at, &c.TZOffset, &c.Message, &c.IsMerge,
			&c.Additions, &c.Deletions, &c.FilesChanged); err != nil {
			return nil, err
		}
		c.ProjectID = projectID
		c.AuthoredAt = fromUnix(at)
		idx[c.SHA] = len(commits)
		commits = append(commits, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	frows, err := tx.QueryContext(ctx, `SELECT f.sha, f.path, f.additions, f.deletions, f.is_test, f.excluded, f.previous_path, f.change_kind, f.binary_file
        FROM commits c JOIN file_changes f USING(project_id,sha)
        WHERE c.project_id=? AND c.authored_at>=? AND c.authored_at<?
        ORDER BY c.authored_at,c.sha,f.path`, projectID, unix(from), unix(to))
	if err != nil {
		return nil, err
	}
	defer frows.Close()
	for frows.Next() {
		var sha string
		var f domain.FileChange
		if err := frows.Scan(&sha, &f.Path, &f.Additions, &f.Deletions, &f.IsTest, &f.Excluded, &f.PreviousPath, &f.Kind, &f.Binary); err != nil {
			return nil, err
		}
		if i, ok := idx[sha]; ok {
			commits[i].Files = append(commits[i].Files, f)
		}
	}
	return commits, frows.Err()
}

func (s *Store) loadMRs(ctx context.Context, projectID int64, to time.Time) ([]domain.MergeRequest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT iid, title, author_id, state, created_at, merged_at, closed_at,
		first_review_at, additions, deletions, comments,reviews_complete,head_revision,provider_bot,provider_author_id FROM merge_requests WHERE project_id=? AND created_at < ? ORDER BY iid`,
		projectID, unix(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var mrs []domain.MergeRequest
	idx := map[int]int{}
	for rows.Next() {
		var mr domain.MergeRequest
		var created int64
		var merged, closed, review sql.NullInt64
		if err := rows.Scan(&mr.IID, &mr.Title, &mr.AuthorID, &mr.State, &created, &merged, &closed,
			&review, &mr.Additions, &mr.Deletions, &mr.Comments, &mr.ReviewsComplete, &mr.HeadRevision, &mr.ProviderBot, &mr.ProviderAuthorID); err != nil {
			return nil, err
		}
		mr.ProjectID = projectID
		mr.CreatedAt = fromUnix(created)
		mr.MergedAt, mr.ClosedAt, mr.FirstReviewAt = fromNull(merged), fromNull(closed), fromNull(review)
		idx[mr.IID] = len(mrs)
		mrs = append(mrs, mr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rrows, err := s.db.QueryContext(ctx, `SELECT iid, author_id, at, comments FROM mr_reviews WHERE project_id=?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	for rrows.Next() {
		var iid int
		var r domain.Review
		var at int64
		if err := rrows.Scan(&iid, &r.AuthorID, &at, &r.Comments); err != nil {
			return nil, err
		}
		r.At = fromUnix(at)
		if i, ok := idx[iid]; ok {
			mrs[i].Reviews = append(mrs[i].Reviews, r)
		}
	}
	if err := rrows.Err(); err != nil {
		return nil, err
	}
	rrows.Close()
	events, err := s.db.QueryContext(ctx, `SELECT iid,event_key,author_id,provider_actor_id,kind,revision,paths,at FROM mr_review_events WHERE project_id=? AND at<? ORDER BY at,rowid`, projectID, unix(to))
	if err != nil {
		return nil, err
	}
	defer events.Close()
	for events.Next() {
		iid, r, err := scanProviderReview(events)
		if err != nil {
			return nil, err
		}
		if i, ok := idx[iid]; ok {
			mrs[i].Reviews = append(mrs[i].Reviews, r)
		}
	}
	if err := events.Err(); err != nil {
		return nil, err
	}
	events.Close()
	pulls, err := readPullRows[*domain.Pull](ctx, s, projectID, "SELECT snapshot FROM pull_cache WHERE project_id=?")
	if err != nil {
		return nil, err
	}
	for _, pr := range pulls {
		if i, ok := idx[pr.IID]; ok && pr.EventsOK && !pr.MissingCommits && pr.MergedAt != nil && mrs[i].MergedAt != nil && pr.MergedAt.Equal(*mrs[i].MergedAt) {
			mrs[i].Details = &domain.Pull{CommitsSHA: pr.CommitsSHA}
		}
	}
	for i := range mrs {
		sort.SliceStable(mrs[i].Reviews, func(a, b int) bool { return mrs[i].Reviews[a].At.Before(mrs[i].Reviews[b].At) })
	}
	return mrs, rrows.Err()
}

func (s *Store) loadIssues(ctx context.Context, projectID int64, to time.Time) ([]domain.Issue, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT iid, title, labels, state, author_login, assignee_id, created_at, closed_at
		FROM issues WHERE project_id=? AND created_at < ? ORDER BY iid`, projectID, unix(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Issue
	for rows.Next() {
		var is domain.Issue
		var labels string
		var assignee sql.NullInt64
		var created int64
		var closed sql.NullInt64
		if err := rows.Scan(&is.IID, &is.Title, &labels, &is.State, &is.AuthorLogin, &assignee, &created, &closed); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labels), &is.Labels)
		is.ProjectID = projectID
		is.AssigneeID = assignee.Int64
		is.CreatedAt = fromUnix(created)
		is.ClosedAt = fromNull(closed)
		out = append(out, is)
	}
	return out, rows.Err()
}

// ReserveAssignment prevents replay after a lost response or process crash.
// Only a later observation of an assignee clears the reservation.
func (s *Store) ReserveAssignment(ctx context.Context, project int64, iid int) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE issues SET auto_assignment='pending'
 WHERE project_id=? AND iid=? AND assignee_id IS NULL AND auto_assignment=''`, project, iid)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n > 0 {
		return n > 0, err
	}
	var pending bool
	if err := s.db.QueryRowContext(ctx, `SELECT auto_assignment='pending' FROM issues WHERE project_id=? AND iid=?`, project, iid).Scan(&pending); err != nil {
		return false, err
	}
	if pending {
		return false, fmt.Errorf("проверьте вручную назначение задачи #%d в Т1 Код", iid)
	}
	return false, nil
}

func (s *Store) ConfirmAssignment(ctx context.Context, project int64, iid int) error {
	res, err := s.db.ExecContext(ctx, `UPDATE issues SET auto_assignment='sent'
 WHERE project_id=? AND iid=? AND auto_assignment='pending'`, project, iid)
	if err != nil {
		return err
	}
	return mustAffect(res)
}
