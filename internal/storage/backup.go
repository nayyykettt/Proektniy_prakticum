package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"teampulse/internal/secure"
)

const snapshotName = "teampulse.db"

type Snapshot struct {
	Created   time.Time `json:"created_utc"`
	Revision  string    `json:"revision"`
	Schema    int       `json:"schema"`
	SHA256    string    `json:"sha256"`
	Signature string    `json:"signature,omitempty"`
}

func (s Snapshot) signedData() string {
	s.Signature = ""
	data, _ := json.Marshal(s)
	return "teampulse-backup-v1:" + string(data)
}

// Use a read-only handle, without starting the app or migrating the live DB.
func readOnlyDB(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("ожидается обычный файл SQLite")
	}
	path = filepath.ToSlash(abs)
	if path[0] != '/' {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=trusted_schema(0)&_pragma=busy_timeout(10000)"}
	return sql.Open("sqlite", u.String())
}

func checksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Backup writes the manifest last. A snapshot without a valid manifest cannot
// be restored. The application key must be backed up separately.
func Backup(ctx context.Context, src, out, revision string, box *secure.Box) (s Snapshot, err error) {
	s = Snapshot{Created: time.Now().UTC(), Revision: revision}
	live, err := readOnlyDB(src)
	if err != nil {
		return s, err
	}
	defer live.Close()
	if err = os.Mkdir(out, 0700); err != nil {
		return s, err
	}
	// Only remove files belonging to this call, never an existing destination.
	defer func() {
		if err != nil {
			for _, name := range []string{"manifest.json", snapshotName, snapshotName + "-wal", snapshotName + "-shm", snapshotName + "-journal"} {
				if e := os.Remove(filepath.Join(out, name)); e != nil && !errors.Is(e, os.ErrNotExist) {
					err = errors.Join(err, e)
				}
			}
			err = errors.Join(err, os.Remove(out))
		}
	}()
	path := filepath.Join(out, snapshotName)
	if _, err = live.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return s, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		return s, err
	}
	db, err := readOnlyDB(path)
	if err != nil {
		return s, err
	}
	defer db.Close()
	if err = db.QueryRowContext(ctx, "SELECT max(version) FROM schema_migrations").Scan(&s.Schema); err != nil {
		return s, err
	}
	if _, err = supportedSchema(s.Schema); err != nil {
		return s, err
	}
	if err = checkSnapshot(ctx, db, box, s.Schema); err != nil {
		return s, err
	}
	if s.SHA256, err = checksum(path); err != nil {
		return s, err
	}
	s.Signature = box.Sign(s.signedData())
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return s, err
	}
	return s, os.WriteFile(filepath.Join(out, "manifest.json"), data, 0600)
}

func supportedSchema(version int) (int, error) {
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return 0, err
	}
	if version < 1 || version > len(files) {
		return 0, fmt.Errorf("неподдерживаемая версия схемы %d", version)
	}
	return len(files), nil
}

func checkSnapshot(ctx context.Context, db *sql.DB, box *secure.Box, version int) error {
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("нарушена целостность SQLite")
	}
	var violations int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return errors.New("нарушены внешние ключи SQLite")
	}
	rows, err := db.QueryContext(ctx, `SELECT token_enc FROM projects WHERE length(token_enc)>0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var enc []byte
		if err := rows.Scan(&enc); err != nil {
			return err
		}
		if _, err := box.Decrypt(enc); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// No bot state existed before migration 014. Do not suppress a missing
	// table in a newer schema: that would hide damage rather than migrate it.
	if version < 14 {
		return nil
	}
	bots, err := db.QueryContext(ctx, "SELECT payload FROM review_flow")
	if err != nil {
		return err
	}
	defer bots.Close()
	for bots.Next() {
		var data []byte
		var flow struct{ ProjectBot *struct{ Cipher []byte } }
		if err := bots.Scan(&data); err != nil {
			return err
		}
		if err := json.Unmarshal(data, &flow); err != nil {
			return err
		}
		if flow.ProjectBot != nil {
			if _, err := box.Decrypt(flow.ProjectBot.Cipher); err != nil {
				return err
			}
		}
	}
	return bots.Err()
}

// Restore verifies and migrates a newly created directory. An empty target
// performs the same checks on a temporary copy and discards it.
func Restore(ctx context.Context, src, target string, box *secure.Box) (Snapshot, error) {
	return restore(ctx, src, target, box, nil)
}

// RestoreWithKeyFile installs the original application key in the fresh data
// directory as part of restoration. The snapshot itself never contains a key.
func RestoreWithKeyFile(ctx context.Context, src, target string, key []byte) (Snapshot, error) {
	if target == "" {
		return Snapshot{}, errors.New("требуется новый каталог данных")
	}
	box, err := secure.NewBox(key)
	if err != nil {
		return Snapshot{}, err
	}
	return restore(ctx, src, target, box, key)
}

func restore(ctx context.Context, src, target string, box *secure.Box, key []byte) (s Snapshot, err error) {
	root, err := os.OpenRoot(src)
	if err != nil {
		return s, err
	}
	defer root.Close()
	manifest, err := root.ReadFile("manifest.json")
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(manifest, &s); err != nil {
		return s, err
	}
	if data, ok := box.Verify(s.Signature); !ok || data != s.signedData() {
		return s, errors.New("неверный ключ или повреждённый манифест")
	}
	current, err := supportedSchema(s.Schema)
	if err != nil {
		return s, err
	}
	input, err := root.Open(snapshotName)
	if err != nil {
		return s, err
	}
	defer input.Close()
	verify := target == ""
	if verify {
		target, err = os.MkdirTemp("", "teampulse-verify-*")
	} else {
		err = os.Mkdir(target, 0700)
	}
	if err != nil {
		return s, err
	}
	defer func() {
		if verify || err != nil {
			os.RemoveAll(target)
		}
	}()
	path := filepath.Join(target, snapshotName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return s, err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), input)
	if err = errors.Join(copyErr, f.Sync(), f.Close()); err != nil {
		return s, err
	}
	if hex.EncodeToString(h.Sum(nil)) != s.SHA256 {
		return s, errors.New("не совпала контрольная сумма БД")
	}
	if key != nil {
		f, e := os.OpenFile(filepath.Join(target, "secret.key"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return s, e
		}
		_, e = f.WriteString(hex.EncodeToString(key))
		if err = errors.Join(e, f.Sync(), f.Close()); err != nil {
			return s, err
		}
	}
	st, err := Open(ctx, path)
	if err != nil {
		return s, err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	if err = checkSnapshot(ctx, st.db, box, current); err != nil {
		return s, err
	}
	_, err = st.ListProjects(ctx)
	return s, err
}
