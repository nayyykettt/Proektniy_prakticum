package config

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadDefaultsAndSecret(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != "127.0.0.1:8080" || c.MaxCommits != 20000 || len(c.AppSecret) < 16 {
		t.Fatalf("значения по умолчанию: %+v", c)
	}
	// Секрет сохраняется и переживает перезапуск (иначе токены не расшифровать).
	again, err := Load()
	if err != nil || !bytes.Equal(again.AppSecret, c.AppSecret) {
		t.Fatal("секрет должен быть стабильным между запусками")
	}
}

func TestLoadValidation(t *testing.T) {
	cases := map[string]string{
		"MAX_COMMITS":   "abc",
		"SYNC_INTERVAL": "soon",
		"WORKDAY_START": "20",
		"APP_SECRET":    "short",
		"COOKIE_SECURE": "yes please",
	}
	for k, v := range cases {
		t.Run(k, func(t *testing.T) {
			t.Setenv("DATA_DIR", t.TempDir())
			t.Setenv(k, v)
			if _, err := Load(); err == nil {
				t.Fatalf("%s=%q должно отклоняться", k, v)
			}
		})
	}
}

func TestSecretDoesNotFollowDanglingLink(t *testing.T) {
	t.Setenv("APP_SECRET", "")
	dir := t.TempDir()
	target := filepath.Join(dir, "unexpected")
	if err := os.Symlink(target, filepath.Join(dir, "secret.key")); err != nil {
		t.Skip(err)
	}
	if _, err := loadSecret(dir); err == nil {
		t.Fatal("created secret through symlink")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("unexpected target: %v", err)
	}
}

func TestPrivateExistingDeploymentData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode test")
	}
	parent := filepath.Join(t.TempDir(), "var", "lib")
	dir := filepath.Join(parent, "teampulse")
	if err := os.MkdirAll(filepath.Join(dir, "repos"), 0750); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{parent, dir, filepath.Join(dir, "repos")} {
		if err := os.Chmod(p, 0750); err != nil {
			t.Skip(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "teampulse.db"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATA_DIR", dir)
	t.Setenv("DB_PATH", filepath.Join(dir, "teampulse.db"))
	t.Setenv("APP_SECRET", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.DBPath != filepath.Join(dir, "teampulse.db") {
		t.Fatal("wrong DB path")
	}
	for p, want := range map[string]os.FileMode{parent: 0750, dir: 0700, filepath.Join(dir, "repos"): 0700, filepath.Join(dir, "secret.key"): 0600} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s: expected %o (%v)", p, want, err)
		}
	}
}
