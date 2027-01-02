// Package httpx — общие для API и веб-интерфейса middleware: авторизация,
// CSRF, заголовки безопасности, логирование, обработка ошибок.
package httpx

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"teampulse/internal/domain"
	"teampulse/internal/secure"
)

const (
	cookieName  = "tp_session"
	sessionTTL  = 12 * time.Hour
	rememberTTL = 30 * 24 * time.Hour

	// Ограничения учётных данных.
	MinLoginLen    = 3
	MaxLoginLen    = 32
	MinPasswordLen = 8
	MaxPasswordLen = 128
)

type ctxKey struct{}

type identity struct {
	user    domain.User
	session string
	bearer  bool // сервисный API-токен: доступ ко всем проектам
}

func (id identity) ok() bool { return id.bearer || id.user.ID != 0 }

// Users — хранилище учётных записей.
type Users interface {
	OAuthUser(ctx context.Context, provider, subject string) (domain.User, error)
	CreateUser(ctx context.Context, login, passwordHash string) (domain.User, error)
	GetUser(ctx context.Context, id int64) (domain.User, error)
	UserByLogin(ctx context.Context, login string) (domain.User, string, error)
	CreateSession(ctx context.Context, userID int64, hash string, expires int64) error
	SessionActive(ctx context.Context, userID int64, hash string, now int64) (bool, error)
	RevokeSession(ctx context.Context, userID int64, hash string) error
}

// Auth — аутентификация пользователей (логин/пароль, cookie-сессия) и Bearer-токен для API.
type Auth struct {
	Box             *secure.Box
	Users           Users
	APIToken        string
	SecureCookie    bool
	TrustLocalProxy bool

	mu        sync.Mutex
	attempts  map[string]*attempt
	lastPrune time.Time
}

type attempt struct {
	count int
	since time.Time
}

func (a *Auth) identify(r *http.Request) identity {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") && a.APIToken != "" {
		if secure.Equal(strings.TrimPrefix(h, "Bearer "), a.APIToken) {
			return identity{bearer: true}
		}
		return identity{}
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return identity{}
	}
	uid, _, ok := a.userSessionDetails(c.Value)
	if !ok {
		return identity{}
	}
	// A valid signature alone is not authorization: only an issued, active
	// server-side session may use a cookie. Legacy cookies fail closed.
	active, err := a.Users.SessionActive(r.Context(), uid, SessionHash(c.Value), time.Now().Unix())
	if err != nil || !active {
		return identity{}
	}
	u, err := a.Users.GetUser(r.Context(), uid)
	if err != nil { // пользователь удалён или БД недоступна — сессия недействительна
		return identity{}
	}
	return identity{user: u, session: c.Value}
}

func current(r *http.Request) identity {
	id, _ := r.Context().Value(ctxKey{}).(identity)
	return id
}

// User возвращает текущего пользователя (ID == 0 — не вошёл или сервисный токен).
func User(r *http.Request) domain.User { return current(r).user }

// IsService — запрос по сервисному API-токену.
func IsService(r *http.Request) bool { return current(r).bearer }

// CanAccess — может ли текущий запрос видеть и изменять проект.
// Пользователь — только свои проекты; сервисный API-токен — все.
func CanAccess(r *http.Request, p domain.Project) bool {
	id := current(r)
	return id.bearer || (id.user.ID != 0 && p.OwnerID == id.user.ID)
}

// CSRFToken — токен для скрытого поля форм текущего пользователя.
func (a *Auth) CSRFToken(r *http.Request) string {
	return a.Box.CSRFToken(current(r).session)
}

// Web требует входа для страниц: неаутентифицированных отправляет на /login.
// Для POST-форм проверяет CSRF-токен.
func (a *Auth) Web(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := a.identify(r)
		if id.user.ID == 0 {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(safeNext(r.URL.RequestURI())), http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				WriteFormError(w, err)
				return
			}
			if !a.Box.CheckCSRF(id.session, r.PostForm.Get("csrf")) {
				http.Error(w, "Недействительный CSRF-токен. Обновите страницу и повторите.", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

// API требует Bearer-токен или сессию. Изменяющие запросы по cookie требуют заголовок X-CSRF-Token.
func (a *Auth) API(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := a.identify(r)
		if !id.ok() {
			JSONError(w, http.StatusUnauthorized, "требуется авторизация: Bearer-токен (API_TOKEN) или вход в систему")
			return
		}
		unsafe := r.Method != http.MethodGet && r.Method != http.MethodHead
		if unsafe && !id.bearer && !a.Box.CheckCSRF(id.session, r.Header.Get("X-CSRF-Token")) {
			JSONError(w, http.StatusForbidden, "отсутствует или неверен X-CSRF-Token")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

// ErrTooManyAttempts — превышен лимит попыток входа/регистрации.
var ErrTooManyAttempts = errors.New("слишком много попыток — повторите через 15 минут")

// ErrBadCredentials — неверный логин или пароль (не уточняем, что именно).
var ErrBadCredentials = errors.New("неверный логин или пароль")

// ValidateCredentials проверяет логин и пароль с повтором при регистрации.
func ValidateCredentials(login, password, confirm string) error {
	if n := utf8.RuneCountInString(login); n < MinLoginLen || n > MaxLoginLen {
		return fmt.Errorf("%w: логин — от %d до %d символов", domain.ErrInvalid, MinLoginLen, MaxLoginLen)
	}
	for _, c := range login {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return fmt.Errorf("%w: логин может содержать только латинские буквы, цифры и символы . _ -", domain.ErrInvalid)
		}
	}
	if n := utf8.RuneCountInString(password); n < MinPasswordLen || n > MaxPasswordLen {
		return fmt.Errorf("%w: пароль — от %d до %d символов", domain.ErrInvalid, MinPasswordLen, MaxPasswordLen)
	}
	if strings.EqualFold(password, login) {
		return fmt.Errorf("%w: пароль не должен совпадать с логином", domain.ErrInvalid)
	}
	if password != confirm {
		return fmt.Errorf("%w: пароли не совпадают", domain.ErrInvalid)
	}
	return nil
}

// Register создаёт учётную запись и открывает сессию.
func (a *Auth) Register(w http.ResponseWriter, r *http.Request, login, password, confirm string) (domain.User, error) {
	login = strings.TrimSpace(login)
	if !a.allow("reg:" + clientIP(r, a.TrustLocalProxy)) { // отдельный от входа счётчик
		return domain.User{}, ErrTooManyAttempts
	}
	if err := ValidateCredentials(login, password, confirm); err != nil {
		return domain.User{}, err
	}
	hash, err := secure.HashPassword(password)
	if err != nil {
		return domain.User{}, err
	}
	u, err := a.Users.CreateUser(r.Context(), login, hash)
	if err == nil {
		err = a.startSession(w, r, u, false)
	}
	return u, err
}

// LoginOAuth открывает сессию после проверки идентификатора у провайдера.
func (a *Auth) LoginOAuth(w http.ResponseWriter, r *http.Request, provider, subject string) error {
	return a.LoginOAuthRemember(w, r, provider, subject, false)
}

// LoginOAuthRemember uses only the preference bound to the verified OAuth flow.
func (a *Auth) LoginOAuthRemember(w http.ResponseWriter, r *http.Request, provider, subject string, remember bool) error {
	u, err := a.Users.OAuthUser(r.Context(), provider, subject)
	if err == nil {
		err = a.startSession(w, r, u, remember)
	}
	return err
}

// Login проверяет логин и пароль и выставляет cookie сессии.
// Ограничивает перебор: не более 10 попыток за 15 минут с одного IP.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request, login, password string) (domain.User, error) {
	return a.LoginRemember(w, r, login, password, false)
}

// LoginRemember issues a persistent cookie only after explicit opt-in.
func (a *Auth) LoginRemember(w http.ResponseWriter, r *http.Request, login, password string, remember bool) (domain.User, error) {
	ip := clientIP(r, a.TrustLocalProxy)
	if !a.allow(ip) {
		return domain.User{}, ErrTooManyAttempts
	}
	u, hash, err := a.Users.UserByLogin(r.Context(), strings.TrimSpace(login))
	if errors.Is(err, domain.ErrNotFound) {
		secure.CheckPassword(password, secure.DummyHash()) // выравниваем время ответа
		return domain.User{}, ErrBadCredentials
	}
	if err != nil {
		return domain.User{}, err
	}
	if !secure.CheckPassword(password, hash) {
		return domain.User{}, ErrBadCredentials
	}
	return u, a.startSession(w, r, u, remember)
}

// SessionHash stores only a one-way hash of the opaque signed cookie.
func SessionHash(raw string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) }

// userSessionDetails verifies the cookie and interprets only user-session claims.
// Numeric subjects are used by ordinary sessions (including pre-existing ones).
// Remembered sessions bind their actual issue time, not a value inferred from
// their remaining lifetime, so a long-lived cookie can never become fresh again.
func (a *Auth) userSessionDetails(raw string) (uid, issued int64, ok bool) {
	subject, exp, ok := a.Box.SessionDetails(raw)
	if !ok {
		return 0, 0, false
	}
	id := subject
	issued = exp - int64(sessionTTL/time.Second)
	if rest, remembered := strings.CutPrefix(subject, "remember-v1:"); remembered {
		var iat string
		id, iat, ok = strings.Cut(rest, ":")
		if !ok {
			return 0, 0, false
		}
		var err error
		issued, err = strconv.ParseInt(iat, 10, 64)
		if err != nil || strconv.FormatInt(issued, 10) != iat || issued <= 0 || issued > exp {
			return 0, 0, false
		}
	}
	uid, err := strconv.ParseInt(id, 10, 64)
	return uid, issued, err == nil && uid > 0 && strconv.FormatInt(uid, 10) == id
}

func (a *Auth) startSession(w http.ResponseWriter, r *http.Request, u domain.User, remember bool) error {
	ttl := sessionTTL
	subject := strconv.FormatInt(u.ID, 10)
	maxAge := 0 // Go omits Max-Age for browser-session cookies.
	var expires time.Time
	if remember {
		ttl = rememberTTL
		subject = fmt.Sprintf("remember-v1:%d:%d", u.ID, time.Now().Unix())
		maxAge = int(ttl / time.Second)
	}
	session := a.Box.NewSession(subject, ttl)
	_, exp, ok := a.Box.SessionDetails(session)
	if !ok {
		return errors.New("ошибка создания сессии")
	}
	if err := a.Users.CreateSession(r.Context(), u.ID, SessionHash(session), exp); err != nil {
		return err
	}
	if remember {
		expires = time.Unix(exp, 0).UTC()
	}
	a.setMarker(w, session, maxAge, expires)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: session, Path: "/",
		HttpOnly: true, Secure: a.SecureCookie, SameSite: http.SameSiteStrictMode, MaxAge: maxAge, Expires: expires,
	})
	return nil
}

// LoggedIn — есть ли у запроса действующая пользовательская сессия (для страниц входа).
func (a *Auth) LoggedIn(r *http.Request) bool { return a.identify(r).user.ID != 0 }

// Logout revokes the exact server-side session and then clears browser cookies.
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) error {
	id := current(r)
	if id.user.ID != 0 && id.session != "" {
		if err := a.Users.RevokeSession(r.Context(), id.user.ID, SessionHash(id.session)); err != nil {
			return err
		}
	}
	a.ClearSessionCookies(w)
	return nil
}

// ClearSessionCookies is used after account deletion; its sessions were
// already revoked atomically by the database foreign-key cascade.
func (a *Auth) ClearSessionCookies(w http.ResponseWriter) {
	a.setMarker(w, "", -1, time.Time{})
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: a.SecureCookie, SameSite: http.SameSiteStrictMode})
}

func (a *Auth) allow(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.attempts == nil {
		a.attempts = map[string]*attempt{}
	}
	now := time.Now()
	if now.Sub(a.lastPrune) >= time.Minute {
		for key, saved := range a.attempts {
			if now.Sub(saved.since) >= 15*time.Minute {
				delete(a.attempts, key)
			}
		}
		a.lastPrune = now
	}
	at := a.attempts[ip]
	if at == nil && len(a.attempts) >= 10_000 {
		return false
	}
	if at == nil || now.Sub(at.since) >= 15*time.Minute {
		at = &attempt{since: now}
		a.attempts[ip] = at
	}
	at.count++
	return at.count <= 10
}

func clientIP(r *http.Request, trustLocalProxy bool) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	// Локальный HTTPS-прокси перезаписывает X-Real-IP адресом клиента.
	if peer := net.ParseIP(host); trustLocalProxy && peer != nil && peer.IsLoopback() {
		if forwarded := net.ParseIP(r.Header.Get("X-Real-IP")); forwarded != nil {
			return forwarded.String()
		}
	}
	return host
}

// WriteFormError reports malformed or oversized form submissions.
func WriteFormError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "слишком большой запрос", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "некорректные данные формы", http.StatusBadRequest)
}

// safeNext допускает только локальные пути для редиректа после входа (защита от open redirect).
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n\t") {
		return "/"
	}
	return next
}

// SafeNext — экспортируемая версия для обработчика входа.
func SafeNext(next string) string { return safeNext(next) }

// Маркер не принимается сервером для авторизации. Он позволяет закрыть
// автономный экран при смене сессии, не раскрывая HttpOnly cookie.
func marker(session string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("offline:"+session)))
}

func (a *Auth) setMarker(w http.ResponseWriter, session string, maxAge int, expires time.Time) {
	http.SetCookie(w, &http.Cookie{Name: "tp_view", Value: marker(session), Path: "/", MaxAge: maxAge, Expires: expires, Secure: a.SecureCookie, SameSite: http.SameSiteStrictMode})
}

func (a *Auth) OfflineSession(r *http.Request) (string, int64) {
	s := current(r).session
	_, exp, ok := a.Box.SessionDetails(s)
	if !ok {
		return "", 0
	}
	// Persistent online access does not extend an offline snapshot beyond 12 hours.
	return marker(s), min(exp, time.Now().Add(sessionTTL).Unix())
}
