package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"teampulse/internal/config"
	"teampulse/internal/domain"
	"teampulse/internal/secure"
	"teampulse/internal/storage"
)

func TestSnapshotCommandsRestoreBothKeyModes(t *testing.T) {
	for _, mode := range []string{"file", "environment"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			t.Setenv("DATA_DIR", dir)
			t.Setenv("DB_PATH", filepath.Join(dir, "source.db"))
			key := []byte("only-a-test-recovery-key")
			if mode == "file" {
				t.Setenv("APP_SECRET", "")
				if err := os.WriteFile(filepath.Join(dir, "secret.key"), []byte(hex.EncodeToString(key)), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				t.Setenv("APP_SECRET", string(key))
			}
			st, err := storage.Open(ctx, os.Getenv("DB_PATH"))
			if err != nil {
				t.Fatal(err)
			}
			box, err := secure.NewBox(key)
			if err != nil {
				t.Fatal(err)
			}
			token, err := box.Encrypt("synthetic-token")
			if err != nil {
				t.Fatal(err)
			}
			p := domain.Project{Name: "fixture", RepoURL: "local", TokenEnc: token}
			if err = st.CreateProject(ctx, &p); err != nil {
				t.Fatal(err)
			}
			if err = st.Close(); err != nil {
				t.Fatal(err)
			}
			snap := filepath.Join(dir, "snapshot")
			target := filepath.Join(dir, "restored")
			if err = snapshotCmd(ctx, "backup", []string{"-out", snap}); err != nil {
				t.Fatal(err)
			}
			if err = snapshotCmd(ctx, "verify", []string{"-in", snap}); err != nil {
				t.Fatal(err)
			}
			if err = snapshotCmd(ctx, "restore", []string{"-in", snap, "-out", target}); err != nil {
				t.Fatal(err)
			}
			assertMode := func(path string, want os.FileMode) {
				t.Helper()
				fi, e := os.Stat(path)
				if e != nil {
					t.Fatal(e)
				}
				if fi.Mode().Perm() != want {
					t.Fatalf("%s: perm %o, want %o", filepath.Base(path), fi.Mode().Perm(), want)
				}
			}
			assertMode(snap, 0700)
			assertMode(target, 0700)
			assertMode(filepath.Join(target, "teampulse.db"), 0600)
			if _, err = os.Stat(filepath.Join(snap, "secret.key")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected key in archive")
			}
			if mode == "file" {
				assertMode(filepath.Join(target, "secret.key"), 0600)
			} else if _, err = os.Stat(filepath.Join(target, "secret.key")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("environment key written to disk")
			}
			restoredKey, err := config.ExistingSecret(target)
			if err != nil || !bytes.Equal(restoredKey, key) {
				t.Fatal("failed to load original key from restored configuration")
			}
			st, err = storage.Open(ctx, filepath.Join(target, "teampulse.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			got, err := st.GetProject(ctx, p.ID)
			if err != nil {
				t.Fatal(err)
			}
			b, err := secure.NewBox(restoredKey)
			if err != nil {
				t.Fatal(err)
			}
			if plaintext, err := b.Decrypt(got.TokenEnc); err != nil || plaintext != "synthetic-token" {
				t.Fatal("restored project token unusable")
			}
		})
	}
}
