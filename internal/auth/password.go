package auth

import (
	"errors"
	"fmt"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// bcryptCost 12 takes roughly 250 ms per guess: slow enough to hurt an attacker who stole
// the database, fast enough for a person logging in. A variable only so that integration
// tests can lower it (export_test.go); nothing else changes it.
var bcryptCost = 12

// maxPasswordBytes is bcrypt's limit. Longer passwords are refused instead of silently cut.
const maxPasswordBytes = 72

// MinPasswordBytes is the shortest new password accepted. Long beats complex: a phrase of a
// few words is both easier to remember and harder to guess than "P@ssw0rd!".
const MinPasswordBytes = 12

// PasswordError says why a new password is refused. Message is written for people.
type PasswordError struct {
	Code    string // WEAK_PASSWORD or PASSWORD_UNCHANGED (api/openapi.yaml, POST /auth/password)
	Message string
}

func (e *PasswordError) Error() string { return "password refused: " + e.Message }

// CheckNewPassword applies the rules for a new password: 12 to 72 bytes (bcrypt's limit),
// valid UTF-8, and no control characters. The last rule exists because a stray Esc or
// arrow key at a hidden prompt once ended up inside a production password, which then
// worked from a script but could never be typed into a browser.
func CheckNewPassword(password string) error {
	weak := func(msg string) error { return &PasswordError{Code: "WEAK_PASSWORD", Message: msg} }
	switch {
	case len(password) < MinPasswordBytes:
		return weak(fmt.Sprintf("Use at least %d characters. A phrase of a few words works well.", MinPasswordBytes))
	case len(password) > maxPasswordBytes:
		return weak("Use at most 72 characters (fewer with accents or emoji).")
	case !utf8.ValidString(password):
		return weak("The password contains characters that are not valid text.")
	}
	for _, r := range password {
		if unicode.IsControl(r) {
			return weak("The password contains an invisible control character, often from a stray key such as Esc. Type it again.")
		}
	}
	return nil
}

// ErrPasswordTooLong means the password is over bcrypt's 72-byte limit.
var ErrPasswordTooLong = errors.New("password is longer than 72 bytes")

// HashPassword returns a bcrypt hash of password.
func HashPassword(password string) (string, error) {
	if len(password) > maxPasswordBytes {
		return "", ErrPasswordTooLong
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(h), nil
}

func passwordMatches(hash, password string) bool {
	if len(password) > maxPasswordBytes {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// dummyHash is checked when the login matches no account, so that "no such user" takes
// as long as "wrong password" and response times do not reveal which accounts exist.
var dummyHash = sync.OnceValue(func() string {
	h, err := bcrypt.GenerateFromPassword([]byte("not-a-real-password"), bcryptCost)
	if err != nil {
		panic(err) // only fails for over-long input or a broken random source
	}
	return string(h)
})
