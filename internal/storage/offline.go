package storage

import (
	"context"
	"fmt"

	"teampulse/internal/domain"
)

// StableRead проверяет, что между несколькими запросами аналитики не было
// записи. PRAGMA data_version сравнима только на одном соединении, поэтому
// резервируем его отдельно. Остальные запросы идут через пул, без блокировки
// записи в SQLite. Даже запись в другом проекте потребует повторной попытки.
func (s *Store) StableRead(ctx context.Context, read func() error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var before, after int64
	if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&before); err != nil {
		return err
	}
	if err := read(); err != nil {
		return err
	}
	if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&after); err != nil {
		return err
	}
	if before != after {
		return fmt.Errorf("%w: данные изменились, повторите загрузку", domain.ErrConflict)
	}
	return nil
}

// FitsOfflineWindow отсекает слишком большие выгрузки до расчёта метрик.
// LIMIT позволяет остановиться, не считая историю целиком.
func (s *Store) FitsOfflineWindow(ctx context.Context, id int64, p domain.Period, maxCommits, maxFiles int) (bool, error) {
	var fits bool
	err := s.db.QueryRowContext(ctx, `
		SELECT NOT EXISTS (
			SELECT 1 FROM commits WHERE project_id=?1 AND authored_at>=?2 AND authored_at<?3
			LIMIT 1 OFFSET ?4
		) AND NOT EXISTS (
			SELECT 1 FROM commits c CROSS JOIN file_changes f USING(project_id,sha)
			WHERE c.project_id=?1 AND c.authored_at>=?2 AND c.authored_at<?3
			LIMIT 1 OFFSET ?5
		)`, id, unix(p.From), unix(p.To), maxCommits, maxFiles).Scan(&fits)
	return fits, err
}
