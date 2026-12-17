package web

import (
	"context"
	"io"
	"net/http"

	"github.com/r59q/forge-tools/forge-chat/service/internal/gatewayauth"
	"github.com/r59q/forge-tools/forge-chat/service/subscribers"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const (
	proofHeader    = "X-Forge-Subscriber-Token" // Browser proof, consumed locally.
	subscriberID   = "X-Forge-Subscriber"       // Verified assertions for Agents.
	operatorHeader = "X-Forge-Operator"
)

// Delegation enables operator setup, verified gateway identity, and subscriber-bound Agents calls.
type Delegation struct {
	Operator    forgeauth.Credentials
	Token       forgeauth.Credentials
	Gateway     forgeauth.Credentials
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

type callerKind int

const (
	callerNone callerKind = iota
	callerChat
	callerOperator
	callerGatewayAdmin
	callerGatewayMember
)

type caller struct {
	kind   callerKind
	userID string
}

// identify resolves the caller's authority using only the HTTP Authorization and
// gateway identity headers. Legacy chat and operator bearers are matched first
// so they never trust gateway identity assertions.
func (d *Delegation) identify(r *http.Request, chat forgeauth.Credentials) caller {
	md := gatewayauth.RequestMetadata(r.Header)
	ctx := r.Context()
	if gatewayauth.AuthorizeBearer(ctx, md, chat) {
		return caller{kind: callerChat}
	}
	if gatewayauth.AuthorizeBearer(ctx, md, d.Operator) {
		return caller{kind: callerOperator}
	}
	if id, ok := gatewayauth.Authenticate(ctx, md, d.Gateway); ok {
		if id.Role == gatewayauth.RoleAdmin {
			return caller{kind: callerGatewayAdmin, userID: id.UserID}
		}
		return caller{kind: callerGatewayMember, userID: id.UserID}
	}
	return caller{kind: callerNone}
}

func (d *Delegation) authorizeChat(chat forgeauth.Credentials, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch d.identify(r, chat).kind {
		case callerChat, callerGatewayAdmin, callerGatewayMember:
			next.ServeHTTP(w, r)
		default:
			http.Error(w, "Authentication required", http.StatusUnauthorized)
		}
	})
}
