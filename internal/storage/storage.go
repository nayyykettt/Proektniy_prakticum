// Package storage — слой хранения на SQLite (pure Go драйвер, без CGO).
package storage

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
	_ "modernc.org/sqlite"

	"teampulse/internal/secure"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store — доступ к базе данных.
type Store struct {
	db                 *sql.DB
	defaultScorePolicy atomic.Value
	historyReads       singleflight.Group
	writeEpoch         atomic.Uint64
}

// Open открывает (или создаёт) базу и применяет миграции.
func Open(ctx context.Context, path string) (*Store, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Never repair permissions of an arbitrary DB_PATH parent. It must not be
	// writable by other users (SQLite creates auxiliary files there).
	parent, err := os.Lstat(filepath.Dir(absPath))
	if err != nil || !parent.IsDir() || parent.Mode().Perm()&0022 != 0 {
		return nil, fmt.Errorf("каталог БД должен быть обычным и недоступным для записи другим пользователям")
	}
	// Check auxiliary files before opening SQLite, which could otherwise
	// follow an existing link. Later WAL/SHM files inherit private DB mode.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := secure.PrivateFile(absPath+suffix, false); err != nil {
			return nil, fmt.Errorf("защита вспомогательного файла БД: %w", err)
		}
	}
	if err := secure.PrivateFile(absPath, true); err != nil {
		return nil, fmt.Errorf("защита базы данных: %w", err)
	}
	dbPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}
	uri := url.URL{Scheme: "file", Path: dbPath, RawQuery: url.Values{
		// Claim the writer before reading aliases. A deferred read transaction
		// cannot wait for a write upgrade after another writer changes its snapshot.
		"_txlock": {"immediate"},
		"_pragma": {"busy_timeout(10000)", "foreign_keys(1)", "trusted_schema(0)", "journal_mode(WAL)", "synchronous(NORMAL)"},
	}.Encode()}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("открытие БД: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close закрывает базу.
func (s *Store) Close() error { return s.db.Close() }

// Ping проверяет доступность базы (для healthcheck).
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// migrate применяет миграции на одном соединении с выключенными внешними ключами
// (рекомендуемая SQLite процедура пересоздания таблиц), затем проверяет целостность.
func (s *Store) migrate(ctx context.Context) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA foreign_keys = ON`) //nolint:errcheck
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, f := range files {
		name := strings.TrimPrefix(f, "migrations/")
		version, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("имя миграции %s: %w", name, err)
		}
		var exists int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			continue
		}
		body, err := migrations.ReadFile(f)
		if err != nil {
			return err
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("миграция %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version) VALUES (?)`, version); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return fmt.Errorf("миграции нарушили внешние ключи")
	}
	return rows.Err()
}

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// A new request must not join a read started before a completed import or author merge.
	s.writeEpoch.Add(1)
	return nil
}

// Хелперы преобразования времени: в БД — Unix-секунды, NULL для отсутствующих.

func unix(t time.Time) int64 { return t.Unix() }

func unixPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Unix()
}

func fromUnix(v int64) time.Time { return time.Unix(v, 0).UTC() }

func fromNull(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := fromUnix(v.Int64)
	return &t
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Stats exposes pool counters without exposing the underlying database.
func (s *Store) Stats() sql.DBStats { return s.db.Stats() }
