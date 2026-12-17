package users

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
)

const (
	pkceMethodS256 = "S256"
	secretBytes    = 32
	idBytes        = 16
)

func randomID(prefix string) string {
	var raw [idBytes]byte
	_, _ = rand.Read(raw[:])
	return prefix + hex.EncodeToString(raw[:])
}

func randomSecret() (string, [sha256.Size]byte) {
	var raw [secretBytes]byte
	_, _ = rand.Read(raw[:])
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	return token, sha256.Sum256([]byte(token))
}

func randomToken() string {
	token, _ := randomSecret()
	return token
}

func digestSecret(secret string) [sha256.Size]byte {
	return sha256.Sum256([]byte(secret))
}

func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func constantTimeDigestEqual(a, b []byte) bool {
	if len(a) != sha256.Size || len(b) != sha256.Size {
		return false
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}
