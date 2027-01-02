// Package config загружает настройки сервиса из переменных окружения.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"teampulse/internal/secure"
)

type OAuthClient struct {
	ID, Secret string
}

// Config — все настройки сервиса. Источник — только переменные окружения,
// чтобы одинаково работать локально, в Docker и на любом хостинге.
type Config struct {
	MetricsPort int
	Addr        string // адрес HTTP-сервера
	DataDir     string // каталог для БД и клонов репозиториев
	DBPath      string
	ReposDir    string

	AppSecret       []byte // ключ для шифрования токенов и подписи cookie
	APIToken        string // сервисный Bearer-токен для JSON API (доступ ко всем проектам)
	CookieSecure    bool
	OAuthBaseURL    string
	Google, GitHub  OAuthClient
	TrustLocalProxy bool

	AllowLocalRepos bool          // разрешить локальные пути и приватные адреса (dev/тесты)
	MaxCommits      int           // максимум новых коммитов за одну синхронизацию
	CloneTimeout    time.Duration // таймаут клонирования/fetch
	SyncInterval    time.Duration // период автосинхронизации (0 — выключено)
	ReportInterval  time.Duration // период автогенерации отчётов (0 — выключено)
	ExcludePatterns []string      // дополнительные шаблоны исключаемых файлов

	WorkdayStart int // начало рабочего дня (час, локальное время коммита)
	WorkdayEnd   int // конец рабочего дня

	PolicyPath string // путь к политике Zerocracy (JSON); пусто — политика по умолчанию
	AutoAssign bool   // назначать задачи в Т1 Код автоматически
}

// Load читает окружение и валидирует значения.
func Load() (*Config, error) {
	c := &Config{
		Addr:            env("ADDR", "127.0.0.1:8080"),
		DataDir:         env("DATA_DIR", "./data"),
		APIToken:        os.Getenv("API_TOKEN"),
		PolicyPath:      os.Getenv("ZEROCRACY_POLICY"),
		ExcludePatterns: splitList(os.Getenv("EXCLUDE_PATTERNS")),
	}
	var errs []error
	c.MetricsPort = envInt("METRICS_PORT", 0, &errs)
	if c.MetricsPort < 0 || c.MetricsPort > 65535 {
		errs = append(errs, errors.New("METRICS_PORT должен быть от 0 до 65535"))
	}
	c.OAuthBaseURL = strings.TrimRight(env("OAUTH_BASE_URL", "http://localhost:8080"), "/")
	c.Google = OAuthClient{os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET")}
	c.GitHub = OAuthClient{os.Getenv("GITHUB_CLIENT_ID"), os.Getenv("GITHUB_CLIENT_SECRET")}
	u, err := url.Parse(c.OAuthBaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) {
		errs = append(errs, errors.New("OAUTH_BASE_URL должен содержать HTTPS-адрес без пути или локальный HTTP-адрес"))
	}
	c.TrustLocalProxy = envBool("TRUST_LOCAL_PROXY", false, &errs)
	c.CookieSecure = envBool("COOKIE_SECURE", false, &errs)
	c.AllowLocalRepos = envBool("ALLOW_LOCAL_REPOS", false, &errs)
	c.AutoAssign = envBool("ZEROCRACY_AUTO_ASSIGN", false, &errs)
	c.MaxCommits = envInt("MAX_COMMITS", 20000, &errs)
	c.WorkdayStart = envInt("WORKDAY_START", 9, &errs)
	c.WorkdayEnd = envInt("WORKDAY_END", 19, &errs)
	c.CloneTimeout = envDuration("CLONE_TIMEOUT", 10*time.Minute, &errs)
	c.SyncInterval = envDuration("SYNC_INTERVAL", 6*time.Hour, &errs)
	c.ReportInterval = envDuration("REPORT_INTERVAL", 7*24*time.Hour, &errs)

	if c.MaxCommits <= 0 {
		errs = append(errs, errors.New("MAX_COMMITS должен быть > 0"))
	}
	if c.WorkdayStart < 0 || c.WorkdayEnd > 24 || c.WorkdayStart >= c.WorkdayEnd {
		errs = append(errs, errors.New("WORKDAY_START/WORKDAY_END: ожидается 0 <= start < end <= 24"))
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	c.DBPath = env("DB_PATH", filepath.Join(c.DataDir, "teampulse.db"))
	c.ReposDir = filepath.Join(c.DataDir, "repos")
	if err := secure.PrivateDirectory(c.DataDir, true); err != nil {
		return nil, fmt.Errorf("защита каталога данных: %w", err)
	}
	if err := secure.PrivateDirectory(c.ReposDir, false); err != nil {
		return nil, fmt.Errorf("защита каталога репозиториев: %w", err)
	}
	secret, err := loadSecret(c.DataDir)
	if err != nil {
		return nil, err
	}
	c.AppSecret = secret
	return c, nil
}

// ExistingSecret never creates a replacement key during backup or recovery.
func ExistingSecret(dataDir string) ([]byte, error) {
	if s := os.Getenv("APP_SECRET"); s != "" {
		if len(s) < 16 {
			return nil, errors.New("APP_SECRET должен быть не короче 16 символов")
		}
		return []byte(s), nil
	}
	path := filepath.Join(dataDir, "secret.key")
	if err := secure.PrivateFile(path, false); err != nil {
		return nil, fmt.Errorf("защита файла секрета: %w", err)
	}
	if b, err := os.ReadFile(path); err == nil {
		return hexDecode(strings.TrimSpace(string(b)))
	} else {
		return nil, fmt.Errorf("чтение секрета: %w", err)
	}
}
func loadSecret(dataDir string) ([]byte, error) {
	key, err := ExistingSecret(dataDir)
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	path := filepath.Join(dataDir, "secret.key")
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	// Не перезаписываем ключ при одновременном запуске или наличии символьной ссылки.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("создание секрета: %w", err)
	}
	_, writeErr := f.WriteString(hex.EncodeToString(buf))
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return nil, fmt.Errorf("сохранение секрета: %w", err)
	}
	return buf, nil
}

func hexDecode(s string) ([]byte, error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) < 16 {
		return nil, errors.New("повреждён файл secret.key")
	}
	return b, nil
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool, errs *[]error) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s: ожидается true/false", key))
	}
	return b
}

func envInt(key string, def int, errs *[]error) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s: ожидается целое число", key))
	}
	return n
}

func envDuration(key string, def time.Duration, errs *[]error) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		*errs = append(*errs, fmt.Errorf("%s: ожидается длительность, например 6h", key))
	}
	return d
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
