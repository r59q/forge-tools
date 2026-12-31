package users

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	maxUsernameLen    = 64
	minPasswordLen    = 8
	maxPasswordLen    = 128
	passwordSaltBytes = 16
	passwordKeyBytes  = 32
)

// ValidUsername reports whether username is a normalized local username
// matching [a-z0-9][a-z0-9._-]{0,63}.
func ValidUsername(username string) bool {
	if len(username) == 0 || len(username) > maxUsernameLen {
		return false
	}
	for i := range len(username) {
		c := username[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLower && !isDigit {
				return false
			}
			continue
		}
		if !isLower && !isDigit && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// NormalizeUsername trims surrounding whitespace, lowercases username, and
// validates that it matches ValidUsername.
func NormalizeUsername(username string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(username))
	if !ValidUsername(normalized) {
		return "", fmt.Errorf("%w: invalid username", ErrInvalid)
	}
	return normalized, nil
}

func validatePassword(password string) error {
	if len(password) < minPasswordLen || len(password) > maxPasswordLen {
		return fmt.Errorf("%w: password must be between %d and %d characters", ErrInvalid, minPasswordLen, maxPasswordLen)
	}
	if !utf8.ValidString(password) || strings.ContainsRune(password, 0) {
		return fmt.Errorf("%w: invalid password characters", ErrInvalid)
	}
	return nil
}

func hashPassword(password string, iterations int) ([]byte, []byte, error) {
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, fmt.Errorf("%w: generate password salt: %w", ErrStorage, err)
	}
	hash, err := pbkdf2.Key(sha256.New, password, salt, iterations, passwordKeyBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: derive password hash: %w", ErrStorage, err)
	}
	return hash, salt, nil
}

func verifyPassword(password string, salt, expectedHash []byte, iterations int) bool {
	if len(salt) != passwordSaltBytes || len(expectedHash) != passwordKeyBytes || iterations < minPasswordIterations {
		return false
	}
	if len(password) == 0 || len(password) > maxPasswordLen {
		return false
	}
	derived, err := pbkdf2.Key(sha256.New, password, salt, iterations, passwordKeyBytes)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derived, expectedHash) == 1
}

func dummyVerifyPassword(password string, iterations int) {
	if iterations < minPasswordIterations {
		iterations = minPasswordIterations
	}
	if len(password) > maxPasswordLen {
		password = password[:maxPasswordLen]
	}
	var salt [passwordSaltBytes]byte
	_, _ = pbkdf2.Key(sha256.New, password, salt[:], iterations, passwordKeyBytes)
}
