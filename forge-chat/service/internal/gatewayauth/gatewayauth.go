// Package gatewayauth verifies gateway-asserted user identity headers and gRPC metadata.
package gatewayauth

import (
	"context"
	"net/http"

	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/metadata"
)

const (
	// UserIDHeader carries the gateway-verified user ID on HTTP requests.
	UserIDHeader = "X-Forge-User-Id"
	// UserRoleHeader carries the gateway-verified user role on HTTP requests.
	UserRoleHeader = "X-Forge-User-Role"

	userIDMetadata   = "x-forge-user-id"
	userRoleMetadata = "x-forge-user-role"
)

// Role identifies the gateway-verified user role.
type Role string

const (
	// RoleAdmin grants operator setup, machine management, subscriber enrollment, and chat access.
	RoleAdmin Role = "admin"
	// RoleMember grants chat metadata, directory, readiness, and agent access without operator authority.
	RoleMember Role = "member"
)

// Identity holds the verified user subject and role asserted by a trusted gateway.
type Identity struct {
	UserID string
	Role   Role
}

// RequestMetadata extracts only the HTTP transport's Authorization and gateway
// identity headers, ignoring any Grpc-Metadata-* headers.
func RequestMetadata(h http.Header) metadata.MD {
	return metadata.MD{
		"authorization":  h.Values("Authorization"),
		userIDMetadata:   h.Values(UserIDHeader),
		userRoleMetadata: h.Values(UserRoleHeader),
	}
}

// AuthorizeBearer reports whether md contains a single Authorization: Bearer
// value matching token.
func AuthorizeBearer(ctx context.Context, md metadata.MD, token forgeauth.Credentials) bool {
	if token == nil {
		return false
	}
	return servicekit.Authorize(metadata.NewIncomingContext(ctx, md), token) == nil
}

// Authenticate validates the dedicated gateway bearer together with single,
// well-formed X-Forge-User-Id and X-Forge-User-Role assertions.
func Authenticate(ctx context.Context, md metadata.MD, gateway forgeauth.Credentials) (Identity, bool) {
	if !AuthorizeBearer(ctx, md, gateway) {
		return Identity{}, false
	}
	ids := md.Get(userIDMetadata)
	if len(ids) != 1 || !store.ValidID(ids[0]) {
		return Identity{}, false
	}
	roles := md.Get(userRoleMetadata)
	if len(roles) != 1 {
		return Identity{}, false
	}
	role := Role(roles[0])
	if role != RoleAdmin && role != RoleMember {
		return Identity{}, false
	}
	return Identity{UserID: ids[0], Role: role}, true
}
