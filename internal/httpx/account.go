package httpx

import (
	"errors"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"teampulse/internal/secure"
)

var ErrRecentOAuthRequired = errors.New("нужен повторный вход через провайдера")

// AccountUsesPassword reports the credential type for the current owner,
// without exposing password hashes to a page.
func (a *Auth) AccountUsesPassword(r *http.Request) (bool, error) {
	id := current(r)
	if id.user.ID == 0 || id.bearer {
		return false, ErrBadCredentials
	}
	u, hash, err := a.Users.UserByLogin(r.Context(), id.user.Login)
	if err != nil {
		return false, err
	}
	if u.ID != id.user.ID {
		return false, ErrBadCredentials
	}
	return hash != "", nil
}

// ConfirmAccountDeletion checks the current account's password or requires
// a recently issued OAuth session. No password-only account can use the OAuth
// alternative. The rate limit is keyed to the account as well as the client.
func (a *Auth) ConfirmAccountDeletion(r *http.Request, password string) error {
	id := current(r)
	if id.user.ID == 0 || id.bearer {
		return ErrBadCredentials
	}
	key := "account-delete:" + strconv.FormatInt(id.user.ID, 10)
	if !a.allow(key) || !a.allow("account-delete-ip:"+clientIP(r, a.TrustLocalProxy)) {
		return ErrTooManyAttempts
	}
	u, hash, err := a.Users.UserByLogin(r.Context(), id.user.Login)
	if err != nil {
		return err
	}
	if u.ID != id.user.ID {
		return ErrBadCredentials
	}
	if hash == "" {
		subject, expires, ok := a.Box.SessionDetails(id.session)
		now := time.Now().Unix()
		age := now - (expires - int64(sessionTTL.Seconds()))
		if !ok || subject != strconv.FormatInt(u.ID, 10) || age < 0 || age > 300 {
			return ErrRecentOAuthRequired
		}
		return nil
	}
	if utf8.RuneCountInString(password) > MaxPasswordLen || !secure.CheckPassword(password, hash) {
		return ErrBadCredentials
	}
	return nil
}
