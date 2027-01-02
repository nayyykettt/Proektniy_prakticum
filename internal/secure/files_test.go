//go:build unix

package secure

import (
	"os"
	"path/filepath"
	"testing"
)

func mode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != want {
		t.Fatalf("%s: got %o want %o", path, fi.Mode().Perm(), want)
	}
}
func TestPrivateFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "data")
	if err := os.Mkdir(dir, 0750); err != nil {
		t.Fatal(err)
	}
	if err := PrivateDirectory(dir, true); err != nil {
		t.Fatal(err)
	}
	mode(t, root, 0755)
	mode(t, dir, 0700)
	file := filepath.Join(dir, "db")
	if err := PrivateFile(file, true); err != nil {
		t.Fatal(err)
	}
	mode(t, file, 0600)
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if err := PrivateFile(file, true); err != nil {
		t.Fatal(err)
	}
	mode(t, file, 0600)
}
func TestPrivateFilesRejectLinksAndSharedDir(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(root, "other")
	if err := os.WriteFile(other, []byte("unrelated"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(other, 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if err := PrivateFile(link, true); err == nil {
		t.Fatal("followed file symlink")
	}
	mode(t, other, 0644)
	hard := filepath.Join(root, "hardlink")
	if err := os.Link(other, hard); err != nil {
		t.Fatal(err)
	}
	if err := PrivateFile(hard, true); err == nil {
		t.Fatal("accepted hard-linked file")
	}
	mode(t, other, 0644)
	dir := filepath.Join(root, "shared")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "private-other"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := PrivateDirectory(dir, true); err == nil {
		t.Fatal("changed non-app directory")
	}
	mode(t, dir, 0755)
	dirLink := filepath.Join(root, "dirlink")
	if err := os.Symlink(dir, dirLink); err != nil {
		t.Fatal(err)
	}
	if err := PrivateDirectory(dirLink, false); err == nil {
		t.Fatal("followed directory symlink")
	}
	mode(t, dir, 0755)
}

func TestPrivateServiceStateAsHomeAndWorkingDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Chdir(dir)
	if err := PrivateDirectory(dir, true); err == nil {
		t.Fatal("accepted arbitrary home directory")
	}
	for _, name := range []string{"teampulse.db", "secret.key"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0750); err != nil {
		t.Fatal(err)
	}
	if err := PrivateDirectory(dir, true); err == nil {
		t.Fatal("changed permissions of home/cwd")
	}
	mode(t, dir, 0750)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := PrivateDirectory(dir, true); err != nil {
		t.Fatal(err)
	}
}
