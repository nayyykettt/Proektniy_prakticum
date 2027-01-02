package secure

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// PrivateDirectory creates the dedicated application directory, then verifies
// the actual directory before tightening permissions. Existing shared parent
// directories are never chmodded. For DATA_DIR, only empty directories or
// directories bearing an app marker may be repaired if not already private.
func PrivateDirectory(path string, dedicated bool) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if path == filepath.Dir(path) {
		return errors.New("корневой каталог нельзя использовать для данных приложения")
	}
	// A service manager may set both HOME and WorkingDirectory to the
	// dedicated application state directory. Never tighten permissions on a
	// home/cwd; only accept an already-private, existing application store.
	home, homeErr := os.UserHomeDir()
	wd, wdErr := os.Getwd()
	isHomeOrWD := (homeErr == nil && path == home) || (wdErr == nil && path == wd)
	if isHomeOrWD {
		info, err := os.Lstat(path)
		if err != nil || !dedicated || !info.IsDir() || info.Mode().Perm() != 0700 {
			return errors.New("домашний или рабочий каталог должен быть отдельным закрытым каталогом данных TeamPulse")
		}
		for _, name := range []string{"teampulse.db", "secret.key"} {
			marker, err := os.Lstat(filepath.Join(path, name))
			if err != nil || !marker.Mode().IsRegular() || !singleLink(marker) {
				return errors.New("домашний или рабочий каталог не является каталогом данных TeamPulse")
			}
		}
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("ожидается обычный каталог: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || !actual.IsDir() {
		return errors.New("каталог изменился во время проверки")
	}
	if actual.Mode().Perm() == 0700 {
		return nil
	}
	if dedicated {
		entries, err := f.ReadDir(-1)
		if err != nil {
			return err
		}
		own := len(entries) == 0
		for _, entry := range entries {
			switch entry.Name() {
			case "repos", "secret.key", "teampulse.db":
				if entry.Type()&os.ModeSymlink == 0 {
					own = true
				}
			}
		}
		if !own {
			return errors.New("используйте отдельный закрытый DATA_DIR (0700), содержащий только данные TeamPulse")
		}
	}
	return f.Chmod(0700)
}

// PrivateFile accepts only an ordinary nonsymlink file. Create atomically in
// mode 0600, or chmod the opened existing inode only after identity comparison.
func PrivateFile(path string, create bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		return f.Close()
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !singleLink(info) {
		return fmt.Errorf("ожидается обычный файл: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !singleLink(actual) || !os.SameFile(info, actual) {
		return errors.New("файл изменился во время проверки")
	}
	if actual.Mode().Perm() == 0600 {
		return nil
	}
	return f.Chmod(0600)
}
