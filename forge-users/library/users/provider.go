package users

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	maxUserIDLen     = 64
	maxProviderIDLen = 64
	maxSubjectLen    = 512
	maxMetadataLen   = 512
)

// ProviderInfo describes a configured external identity provider.
type ProviderInfo struct {
	ID          string
	DisplayName string
	Kind        string
}

// AuthRequest carries the CSRF state, PKCE challenge, OIDC nonce, and callback
// redirect URI needed by a Provider to build an authorization URL.
type AuthRequest struct {
	State               string
	CodeChallenge       string
	CodeChallengeMethod string
	Nonce               string
	RedirectURI         string
}

// ExchangeRequest carries the authorization code and stored flow secrets needed
// by a Provider to verify the callback and resolve an immutable ExternalIdentity.
type ExchangeRequest struct {
	Code         string
	CodeVerifier string
	Nonce        string
	RedirectURI  string
}

// Provider integrates an external login provider (such as OIDC or GitHub OAuth2)
// with forge-users without depending on transport packages.
type Provider interface {
	// Info returns stable metadata identifying this provider.
	Info() ProviderInfo
	// AuthURL builds the external authorization URL for the given flow request.
	AuthURL(ctx context.Context, req AuthRequest) (string, error)
	// Exchange exchanges the callback authorization code for a verified external identity.
	Exchange(ctx context.Context, req ExchangeRequest) (ExternalIdentity, error)
}

type registeredProvider struct {
	info     ProviderInfo
	provider Provider
}

// ValidUserID reports whether id matches the immutable opaque subject format
// [A-Za-z0-9_-]{1,64} shared across Forge-Tools services.
func ValidUserID(id string) bool {
	if len(id) == 0 || len(id) > maxUserIDLen {
		return false
	}
	for i := range len(id) {
		c := id[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// ValidProviderID reports whether id is a valid stable provider identifier.
func ValidProviderID(id string) bool {
	if len(id) == 0 || len(id) > maxProviderIDLen {
		return false
	}
	for i := range len(id) {
		c := id[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

func validOpaqueText(s string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen || !utf8.ValidString(s) {
		return false
	}
	if strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validateExternalIdentity(ext ExternalIdentity) (ExternalIdentity, error) {
	if !ValidProviderID(ext.ProviderID) {
		return ExternalIdentity{}, fmt.Errorf("%w: invalid provider_id", ErrInvalid)
	}
	if !validOpaqueText(ext.Subject, maxSubjectLen) {
		return ExternalIdentity{}, fmt.Errorf("%w: invalid external subject", ErrInvalid)
	}
	if ext.Issuer != "" && !validOpaqueText(ext.Issuer, maxMetadataLen) {
		return ExternalIdentity{}, fmt.Errorf("%w: invalid issuer", ErrInvalid)
	}
	ext.DisplayName = clampMetadata(ext.DisplayName)
	ext.Login = clampMetadata(ext.Login)
	ext.Email = clampMetadata(ext.Email)
	return ext, nil
}

func clampMetadata(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxMetadataLen {
		return s
	}
	out := s[:maxMetadataLen]
	for len(out) > 0 && !utf8.ValidString(out) {
		out = out[:len(out)-1]
	}
	return out
}
