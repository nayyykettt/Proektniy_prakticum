//go:build unix

package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateDatabaseFiles(t *testing.T) {
	p := filepath.Join(t.TempDir(), "test.sqlite")
	if err := os.WriteFile(p, nil, 0644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, file := range []string{p, p + "-wal", p + "-shm"} {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("%s mode = %o", file, info.Mode().Perm())
		}
	}
}
func TestDatabaseRejectsSymlinkSidecar(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "test.sqlite")
	target := filepath.Join(dir, "unrelated")
	if err := os.WriteFile(target, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p+"-wal"); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), p)
	if err == nil {
		s.Close()
		t.Fatal("accepted symlink WAL")
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0644 {
		t.Fatal("unrelated file modified", err)
	}
}
