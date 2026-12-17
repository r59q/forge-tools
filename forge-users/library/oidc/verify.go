package oidc

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type jwsHeader struct {
	Alg  string   `json:"alg"`
	Kid  string   `json:"kid"`
	Typ  string   `json:"typ"`
	Crit []string `json:"crit"`
}

type idTokenClaims struct {
	Iss               string        `json:"iss"`
	Sub               string        `json:"sub"`
	Aud               audienceClaim `json:"aud"`
	Azp               string        `json:"azp"`
	Exp               *numericDate  `json:"exp"`
	Nbf               *numericDate  `json:"nbf"`
	Iat               *numericDate  `json:"iat"`
	Nonce             string        `json:"nonce"`
	Name              string        `json:"name"`
	PreferredUsername string        `json:"preferred_username"`
	Email             string        `json:"email"`
}

type audienceClaim []string

func (a *audienceClaim) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("%w: missing aud claim", ErrInvalidToken)
	}
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return err
		}
		if single == "" {
			return fmt.Errorf("%w: empty aud claim", ErrInvalidToken)
		}
		*a = []string{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(trimmed, &many); err != nil {
		return err
	}
	if len(many) == 0 {
		return fmt.Errorf("%w: empty aud array", ErrInvalidToken)
	}
	for _, entry := range many {
		if entry == "" {
			return fmt.Errorf("%w: empty aud entry", ErrInvalidToken)
		}
	}
	*a = many
	return nil
}

type numericDate struct {
	t time.Time
}

func (n *numericDate) UnmarshalJSON(data []byte) error {
	var raw float64
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw < 0 || raw > 1e14 {
		return fmt.Errorf("%w: invalid numeric date", ErrInvalidToken)
	}
	sec, frac := math.Modf(raw)
	n.t = time.Unix(int64(sec), int64(frac*float64(time.Second))).UTC()
	return nil
}

type parsedJWT struct {
	header       jwsHeader
	payloadBytes []byte
	signingInput []byte
	signature    []byte
}

func (p *Provider) verifyIDToken(ctx context.Context, jwksURI, rawToken, expectedNonce string) (idTokenClaims, error) {
	jwt, err := parseCompactJWS(rawToken)
	if err != nil {
		return idTokenClaims{}, err
	}
	if err := p.validateJWSHeader(jwt.header); err != nil {
		return idTokenClaims{}, err
	}
	if err := p.verifyJWSSignature(ctx, jwksURI, jwt); err != nil {
		return idTokenClaims{}, err
	}

	var claims idTokenClaims
	if err := json.Unmarshal(jwt.payloadBytes, &claims); err != nil {
		return idTokenClaims{}, fmt.Errorf("%w: decode claims: %w", ErrInvalidToken, err)
	}
	if err := p.validateIDTokenClaims(claims, expectedNonce); err != nil {
		return idTokenClaims{}, err
	}
	return claims, nil
}

func parseCompactJWS(raw string) (parsedJWT, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return parsedJWT{}, fmt.Errorf("%w: malformed compact JWS", ErrInvalidToken)
	}

	headerBytes, err := base64.RawURLEncoding.Strict().DecodeString(parts[0])
	if err != nil {
		return parsedJWT{}, fmt.Errorf("%w: decode header: %w", ErrInvalidToken, err)
	}
	payloadBytes, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		return parsedJWT{}, fmt.Errorf("%w: decode payload: %w", ErrInvalidToken, err)
	}
	sigBytes, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil {
		return parsedJWT{}, fmt.Errorf("%w: decode signature: %w", ErrInvalidToken, err)
	}

	var hdr jwsHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return parsedJWT{}, fmt.Errorf("%w: unmarshal header: %w", ErrInvalidToken, err)
	}

	return parsedJWT{
		header:       hdr,
		payloadBytes: payloadBytes,
		signingInput: []byte(parts[0] + "." + parts[1]),
		signature:    sigBytes,
	}, nil
}

func (p *Provider) validateJWSHeader(hdr jwsHeader) error {
	if len(hdr.Crit) > 0 {
		return fmt.Errorf("%w: unsupported critical JWS header parameters", ErrInvalidToken)
	}
	if hdr.Alg == "" || strings.EqualFold(hdr.Alg, "none") {
		return fmt.Errorf("%w: disallowed signing algorithm %q", ErrInvalidToken, hdr.Alg)
	}
	if _, ok := p.allowedAlgs[hdr.Alg]; !ok {
		return fmt.Errorf("%w: disallowed signing algorithm %q", ErrInvalidToken, hdr.Alg)
	}
	return nil
}

func (p *Provider) verifyJWSSignature(ctx context.Context, jwksURI string, jwt parsedJWT) error {
	snap, err := p.getJWKS(ctx, jwksURI)
	if err != nil {
		return err
	}
	if verifyWithCandidates(snap.keys, jwt) {
		return nil
	}

	// Only refresh on key miss (unknown kid or rotation when kid is absent).
	if jwt.header.Kid != "" && hasMatchingKeyID(snap.keys, jwt.header.Kid, jwt.header.Alg) {
		return fmt.Errorf("%w: signature verification failed", ErrInvalidToken)
	}

	refreshed, didRefresh, err := p.refreshJWKSOnKeyMiss(ctx, jwksURI, snap.fetchedAt)
	if err != nil {
		return err
	}
	if didRefresh && verifyWithCandidates(refreshed.keys, jwt) {
		return nil
	}
	return fmt.Errorf("%w: signature verification failed", ErrInvalidToken)
}

func hasMatchingKeyID(keys []parsedJWK, kid, alg string) bool {
	for _, k := range keys {
		if k.kid == kid && keyCompatibleWithAlg(k, alg) {
			return true
		}
	}
	return false
}

func verifyWithCandidates(keys []parsedJWK, jwt parsedJWT) bool {
	for _, k := range keys {
		if jwt.header.Kid != "" && k.kid != jwt.header.Kid {
			continue
		}
		if !keyCompatibleWithAlg(k, jwt.header.Alg) {
			continue
		}
		if verifySignature(jwt.header.Alg, k.pubKey, jwt.signingInput, jwt.signature) {
			return true
		}
	}
	return false
}

func keyCompatibleWithAlg(k parsedJWK, alg string) bool {
	if k.alg != "" && k.alg != alg {
		return false
	}
	switch alg {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512":
		_, ok := k.pubKey.(*rsa.PublicKey)
		return ok
	case "ES256":
		pub, ok := k.pubKey.(*ecdsa.PublicKey)
		return ok && pub.Curve == elliptic.P256()
	case "ES384":
		pub, ok := k.pubKey.(*ecdsa.PublicKey)
		return ok && pub.Curve == elliptic.P384()
	case "ES512":
		pub, ok := k.pubKey.(*ecdsa.PublicKey)
		return ok && pub.Curve == elliptic.P521()
	case "EdDSA":
		_, ok := k.pubKey.(ed25519.PublicKey)
		return ok
	default:
		return false
	}
}

func verifySignature(alg string, pub any, signingInput, sig []byte) bool {
	switch alg {
	case "RS256":
		return verifyRSAPKCS1v15(pub, crypto.SHA256, signingInput, sig)
	case "RS384":
		return verifyRSAPKCS1v15(pub, crypto.SHA384, signingInput, sig)
	case "RS512":
		return verifyRSAPKCS1v15(pub, crypto.SHA512, signingInput, sig)
	case "PS256":
		return verifyRSAPSS(pub, crypto.SHA256, signingInput, sig)
	case "PS384":
		return verifyRSAPSS(pub, crypto.SHA384, signingInput, sig)
	case "PS512":
		return verifyRSAPSS(pub, crypto.SHA512, signingInput, sig)
	case "ES256":
		return verifyECDSA(pub, elliptic.P256(), 32, crypto.SHA256, signingInput, sig)
	case "ES384":
		return verifyECDSA(pub, elliptic.P384(), 48, crypto.SHA384, signingInput, sig)
	case "ES512":
		return verifyECDSA(pub, elliptic.P521(), 66, crypto.SHA512, signingInput, sig)
	case "EdDSA":
		key, ok := pub.(ed25519.PublicKey)
		return ok && ed25519.Verify(key, signingInput, sig)
	default:
		return false
	}
}

func verifyRSAPKCS1v15(pub any, h crypto.Hash, signingInput, sig []byte) bool {
	key, ok := pub.(*rsa.PublicKey)
	if !ok {
		return false
	}
	digest := hashBytes(h, signingInput)
	return rsa.VerifyPKCS1v15(key, h, digest, sig) == nil
}

func verifyRSAPSS(pub any, h crypto.Hash, signingInput, sig []byte) bool {
	key, ok := pub.(*rsa.PublicKey)
	if !ok {
		return false
	}
	digest := hashBytes(h, signingInput)
	opts := &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: h}
	return rsa.VerifyPSS(key, h, digest, sig, opts) == nil
}

func verifyECDSA(pub any, curve elliptic.Curve, coordSize int, h crypto.Hash, signingInput, sig []byte) bool {
	key, ok := pub.(*ecdsa.PublicKey)
	if !ok || key.Curve != curve || len(sig) != 2*coordSize {
		return false
	}
	r := new(big.Int).SetBytes(sig[:coordSize])
	s := new(big.Int).SetBytes(sig[coordSize:])
	digest := hashBytes(h, signingInput)
	return ecdsa.Verify(key, digest, r, s)
}

func hashBytes(h crypto.Hash, data []byte) []byte {
	hasher := h.New()
	_, _ = hasher.Write(data)
	return hasher.Sum(nil)
}

func (p *Provider) validateIDTokenClaims(claims idTokenClaims, expectedNonce string) error {
	if claims.Iss != p.issuer {
		return fmt.Errorf("%w: issuer mismatch", ErrInvalidToken)
	}
	if !validSubject(claims.Sub) {
		return fmt.Errorf("%w: missing or invalid sub claim", ErrInvalidToken)
	}
	if err := p.validateAudience(claims.Aud, claims.Azp); err != nil {
		return err
	}
	if err := p.validateTimestamps(claims); err != nil {
		return err
	}
	if claims.Nonce == "" || subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return fmt.Errorf("%w: nonce mismatch", ErrInvalidToken)
	}
	return nil
}

func (p *Provider) validateAudience(aud audienceClaim, azp string) error {
	if len(aud) == 0 || !slices.Contains(aud, p.clientID) {
		return fmt.Errorf("%w: audience does not include client_id", ErrInvalidToken)
	}
	if len(aud) > 1 && azp != p.clientID {
		return fmt.Errorf("%w: multi-audience token requires matching azp claim", ErrInvalidToken)
	}
	if azp != "" && azp != p.clientID {
		return fmt.Errorf("%w: azp mismatch", ErrInvalidToken)
	}
	return nil
}

func (p *Provider) validateTimestamps(claims idTokenClaims) error {
	now := p.now()
	if claims.Exp == nil {
		return fmt.Errorf("%w: missing exp claim", ErrInvalidToken)
	}
	if !now.Before(claims.Exp.t.Add(p.clockSkew)) {
		return fmt.Errorf("%w: token expired", ErrInvalidToken)
	}
	if claims.Nbf != nil && now.Add(p.clockSkew).Before(claims.Nbf.t) {
		return fmt.Errorf("%w: token not yet valid", ErrInvalidToken)
	}
	if claims.Iat == nil {
		return fmt.Errorf("%w: missing iat claim", ErrInvalidToken)
	}
	if now.Add(p.clockSkew).Before(claims.Iat.t) {
		return fmt.Errorf("%w: token issued in the future", ErrInvalidToken)
	}
	if p.maxTokenAge > 0 && now.Sub(claims.Iat.t) > p.maxTokenAge+p.clockSkew {
		return fmt.Errorf("%w: token exceeds maximum age", ErrInvalidToken)
	}
	return nil
}

func validSubject(sub string) bool {
	if sub == "" || !utf8.ValidString(sub) || strings.TrimSpace(sub) != sub {
		return false
	}
	for _, r := range sub {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
