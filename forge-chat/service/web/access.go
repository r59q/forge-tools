package web

import (
	"context"
	"io"
	"net/http"

	"github.com/r59q/forge-tools/forge-chat/service/subscribers"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/metadata"
)

const (
	proofHeader    = "X-Forge-Subscriber-Token" // Browser proof, consumed locally.
	subscriberID   = "X-Forge-Subscriber"       // Verified assertions for Agents.
	operatorHeader = "X-Forge-Operator"
)

// Delegation enables operator setup and subscriber-bound Agents calls.
type Delegation struct {
	Operator    forgeauth.Credentials
	Token       forgeauth.Credentials
	Subscribers *subscribers.Registry
}

// LoadSubscribers reads stable subject IDs and SHA-256 token digests from JSON at startup.
func (d *Delegation) LoadSubscribers(r io.Reader) error {
	registry, err := subscribers.ReadLegacy(r)
	if err != nil {
		return err
	}
	d.Subscribers = registry
	return nil
}

func (d *Delegation) subscriber(ctx context.Context, h http.Header) (string, bool) {
	values := h.Values(proofHeader)
	if len(values) == 0 {
		return "", true
	}
	if len(values) != 1 || d.Subscribers == nil {
		return "", false
	}
	return d.Subscribers.Verify(ctx, values[0])
}

func authorized(r *http.Request, token forgeauth.Credentials) bool {
	ctx := metadata.NewIncomingContext(r.Context(), metadata.MD{"authorization": r.Header.Values("Authorization")})
	return token != nil && servicekit.Authorize(ctx, token) == nil
}

func authorize(token forgeauth.Credentials, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, token) {
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
