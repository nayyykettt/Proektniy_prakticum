// Package secure — шифрование секретов, подпись сессий и проверка внешних URL.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Box шифрует и расшифровывает токены доступа (AES-256-GCM).
type Box struct {
	aead cipher.AEAD
	mac  []byte
}

// NewBox выводит из секрета приложения независимые ключи для шифрования и подписи.
func NewBox(secret []byte) (*Box, error) {
	encKey := derive(secret, "token-encryption")
	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead, mac: derive(secret, "session-signing")}, nil
}

func derive(secret []byte, purpose string) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(purpose))
	return h.Sum(nil)
}

// Encrypt шифрует открытый текст; пустая строка остаётся пустой.
func (b *Box) Encrypt(plain string) ([]byte, error) {
	if plain == "" {
		return nil, nil
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, []byte(plain), nil), nil
}

// Decrypt расшифровывает данные, зашифрованные Encrypt.
func (b *Box) Decrypt(data []byte) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	ns := b.aead.NonceSize()
	if len(data) < ns {
		return "", errors.New("повреждённый шифротекст")
	}
	plain, err := b.aead.Open(nil, data[:ns], data[ns:], nil)
	if err != nil {
		return "", errors.New("не удалось расшифровать токен (сменился APP_SECRET?)")
	}
	return string(plain), nil
}

// Sign подписывает значение: "<value>.<hmac>".
func (b *Box) Sign(value string) string {
	return value + "." + b.sig(value)
}

// Verify проверяет подпись и возвращает исходное значение.
func (b *Box) Verify(signed string) (string, bool) {
	i := strings.LastIndexByte(signed, '.')
	if i < 0 {
		return "", false
	}
	value, sig := signed[:i], signed[i+1:]
	if !hmac.Equal([]byte(sig), []byte(b.sig(value))) {
		return "", false
	}
	return value, true
}

func (b *Box) sig(value string) string {
	h := hmac.New(sha256.New, b.mac)
	h.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// NewSession создаёт подписанное значение cookie: "<субъект>|<истекает>|<nonce>".
// Субъект — ID пользователя.
func (b *Box) NewSession(subject string, ttl time.Duration) string {
	nonce := make([]byte, 12)
	_, _ = rand.Read(nonce)
	exp := time.Now().Add(ttl).Unix()
	return b.Sign(fmt.Sprintf("%s|%d|%s", subject, exp, base64.RawURLEncoding.EncodeToString(nonce)))
}

// ParseSession проверяет cookie и возвращает субъект сессии.
func (b *Box) ParseSession(cookie string) (string, bool) {
	subject, _, ok := b.SessionDetails(cookie)
	return subject, ok
}

// SessionDetails возвращает срок действия только после проверки подписи.
func (b *Box) SessionDetails(cookie string) (string, int64, bool) {
	v, ok := b.Verify(cookie)
	if !ok {
		return "", 0, false
	}
	parts := strings.Split(v, "|")
	if len(parts) != 3 {
		return "", 0, false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", 0, false
	}
	return parts[0], exp, true
}

// CSRFToken — токен формы, привязанный к сессии.
func (b *Box) CSRFToken(session string) string {
	return b.sig("csrf:" + session)
}

// CheckCSRF сравнивает токен формы с ожидаемым за постоянное время.
func (b *Box) CheckCSRF(session, token string) bool {
	return subtle.ConstantTimeCompare([]byte(b.CSRFToken(session)), []byte(token)) == 1
}

// Equal сравнивает секреты за постоянное время.
func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Mask скрывает секрет для логов: "glpa…9f".
func Mask(s string) string {
	if len(s) <= 6 {
		return "***"
	}
	return s[:4] + "…" + s[len(s)-2:]
}
