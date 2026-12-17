package oidc

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"slices"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/internal/oauthhttp"
)

const (
	minRSAModulusBits = 2048
	minRSAExponent    = 3
)

type parsedJWK struct {
	kid    string
	alg    string
	kty    string
	pubKey any
}

type cachedJWKS struct {
	jwksURI   string
	keys      []parsedJWK
	fetchedAt time.Time
	expiresAt time.Time
}

type rawJWK struct {
	Kty    string   `json:"kty"`
	Use    string   `json:"use"`
	KeyOps []string `json:"key_ops"`
	Alg    string   `json:"alg"`
	Kid    string   `json:"kid"`
	N      string   `json:"n"`
	E      string   `json:"e"`
	Crv    string   `json:"crv"`
	X      string   `json:"x"`
	Y      string   `json:"y"`
}

func (p *Provider) getJWKS(ctx context.Context, jwksURI string) (cachedJWKS, error) {
	now := p.now()
	if snap, ok := p.cachedJWKSSnapshot(jwksURI, now); ok {
		return snap, nil
	}

	p.jwksFetchMu.Lock()
	defer p.jwksFetchMu.Unlock()

	now = p.now()
	if snap, ok := p.cachedJWKSSnapshot(jwksURI, now); ok {
		return snap, nil
	}
	return p.fetchAndStoreJWKS(ctx, jwksURI)
}

func (p *Provider) refreshJWKSOnKeyMiss(ctx context.Context, jwksURI string, prevFetchedAt time.Time) (cachedJWKS, bool, error) {
	p.jwksFetchMu.Lock()
	defer p.jwksFetchMu.Unlock()

	p.mu.RLock()
	cur := p.jwks
	p.mu.RUnlock()

	// Another goroutine already refreshed the JWKS after prevFetchedAt.
	if cur != nil && cur.jwksURI == jwksURI && cur.fetchedAt.After(prevFetchedAt) {
		return *cur, true, nil
	}
	if cur != nil && cur.jwksURI == jwksURI && p.now().Sub(cur.fetchedAt) < p.jwksMinRefreshInterval {
		return *cur, false, nil
	}

	refreshed, err := p.fetchAndStoreJWKS(ctx, jwksURI)
	if err != nil {
		return cachedJWKS{}, false, err
	}
	return refreshed, true, nil
}

func (p *Provider) cachedJWKSSnapshot(jwksURI string, now time.Time) (cachedJWKS, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.jwks != nil && p.jwks.jwksURI == jwksURI && now.Before(p.jwks.expiresAt) {
		return *p.jwks, true
	}
	return cachedJWKS{}, false
}

func (p *Provider) fetchAndStoreJWKS(ctx context.Context, jwksURI string) (cachedJWKS, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return cachedJWKS{}, fmt.Errorf("%w: build request: %w", ErrJWKS, err)
	}
	req.Header.Set("Accept", acceptJSON)

	status, body, err := oauthhttp.Do(ctx, p.client, req, p.maxResponseBytes)
	if err != nil {
		return cachedJWKS{}, fmt.Errorf("%w: %w", ErrJWKS, err)
	}
	if status != http.StatusOK {
		return cachedJWKS{}, fmt.Errorf("%w: unexpected status %d", ErrJWKS, status)
	}

	keys, err := parseJWKS(body)
	if err != nil {
		return cachedJWKS{}, err
	}

	fetchedAt := p.now()
	snap := cachedJWKS{
		jwksURI:   jwksURI,
		keys:      keys,
		fetchedAt: fetchedAt,
		expiresAt: fetchedAt.Add(p.jwksTTL),
	}

	p.mu.Lock()
	p.jwks = &snap
	p.mu.Unlock()
	return snap, nil
}

func parseJWKS(body []byte) ([]parsedJWK, error) {
	var set struct {
		Keys []rawJWK `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("%w: decode key set: %w", ErrJWKS, err)
	}

	keys := make([]parsedJWK, 0, len(set.Keys))
	for _, raw := range set.Keys {
		parsed, ok := parseSigningJWK(raw)
		if ok {
			keys = append(keys, parsed)
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: no usable asymmetric signing keys", ErrJWKS)
	}
	return keys, nil
}

func parseSigningJWK(raw rawJWK) (parsedJWK, bool) {
	if raw.Use != "" && raw.Use != "sig" {
		return parsedJWK{}, false
	}
	if len(raw.KeyOps) > 0 && !slices.Contains(raw.KeyOps, "verify") {
		return parsedJWK{}, false
	}
	if raw.Alg != "" && !isSupportedAsymmetricAlg(raw.Alg) {
		return parsedJWK{}, false
	}

	var pub any
	var ok bool
	switch raw.Kty {
	case "RSA":
		pub, ok = parseRSAJWK(raw)
	case "EC":
		pub, ok = parseECJWK(raw)
	case "OKP":
		pub, ok = parseOKPJWK(raw)
	default:
		return parsedJWK{}, false
	}
	if !ok {
		return parsedJWK{}, false
	}
	return parsedJWK{
		kid:    raw.Kid,
		alg:    raw.Alg,
		kty:    raw.Kty,
		pubKey: pub,
	}, true
}

func parseRSAJWK(raw rawJWK) (*rsa.PublicKey, bool) {
	nBytes, err := base64.RawURLEncoding.Strict().DecodeString(raw.N)
	if err != nil || len(nBytes) == 0 {
		return nil, false
	}
	eBytes, err := base64.RawURLEncoding.Strict().DecodeString(raw.E)
	if err != nil || len(eBytes) == 0 || len(eBytes) > 8 {
		return nil, false
	}

	n := new(big.Int).SetBytes(nBytes)
	if n.BitLen() < minRSAModulusBits {
		return nil, false
	}
	eBig := new(big.Int).SetBytes(eBytes)
	if !eBig.IsInt64() {
		return nil, false
	}
	eVal := eBig.Int64()
	if eVal < minRSAExponent || eVal > math.MaxInt32 || eVal%2 == 0 {
		return nil, false
	}

	return &rsa.PublicKey{N: n, E: int(eVal)}, true
}

func parseECJWK(raw rawJWK) (*ecdsa.PublicKey, bool) {
	curve, coordSize, ok := ecCurveForName(raw.Crv)
	if !ok {
		return nil, false
	}
	xBytes, err := base64.RawURLEncoding.Strict().DecodeString(raw.X)
	if err != nil || len(xBytes) != coordSize {
		return nil, false
	}
	yBytes, err := base64.RawURLEncoding.Strict().DecodeString(raw.Y)
	if err != nil || len(yBytes) != coordSize {
		return nil, false
	}

	uncompressed := make([]byte, 1+2*coordSize)
	uncompressed[0] = 0x04
	copy(uncompressed[1:1+coordSize], xBytes)
	copy(uncompressed[1+coordSize:], yBytes)

	pub, err := ecdsa.ParseUncompressedPublicKey(curve, uncompressed)
	if err != nil {
		return nil, false
	}
	return pub, true
}

func parseOKPJWK(raw rawJWK) (ed25519.PublicKey, bool) {
	if raw.Crv != "Ed25519" {
		return nil, false
	}
	xBytes, err := base64.RawURLEncoding.Strict().DecodeString(raw.X)
	if err != nil || len(xBytes) != ed25519.PublicKeySize {
		return nil, false
	}
	return ed25519.PublicKey(xBytes), true
}

func ecCurveForName(name string) (elliptic.Curve, int, bool) {
	switch name {
	case "P-256":
		return elliptic.P256(), 32, true
	case "P-384":
		return elliptic.P384(), 48, true
	case "P-521":
		return elliptic.P521(), 66, true
	default:
		return nil, 0, false
	}
}
