package gatewayauth_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-chat/service/internal/gatewayauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"google.golang.org/grpc/metadata"
)

func TestRequestMetadataIgnoresGrpcMetadataHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer gw-token")
	h.Set("Grpc-Metadata-Authorization", "Bearer spoofed")
	h.Set("Grpc-Metadata-X-Forge-User-Id", "spoofed-id")
	h.Set("Grpc-Metadata-X-Forge-User-Role", "admin")

	md := gatewayauth.RequestMetadata(h)
	if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer gw-token" {
		t.Fatalf("authorization = %v", got)
	}
	if len(md.Get("x-forge-user-id")) != 0 || len(md.Get("x-forge-user-role")) != 0 {
		t.Fatalf("unexpected identity metadata from Grpc-Metadata headers: %v", md)
	}
}

func TestAuthenticateValidatesBearerAndIdentity(t *testing.T) {
	gw := forgeauth.StaticToken("gateway-secret-token")
	ctx := t.Context()

	for _, tc := range []struct {
		name string
		md   metadata.MD
		want gatewayauth.Identity
	}{
		{
			name: "admin",
			md:   metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", "Admin_01-a", "x-forge-user-role", "admin"),
			want: gatewayauth.Identity{UserID: "Admin_01-a", Role: gatewayauth.RoleAdmin},
		},
		{
			name: "member max length id",
			md:   metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", strings.Repeat("a", 64), "x-forge-user-role", "member"),
			want: gatewayauth.Identity{UserID: strings.Repeat("a", 64), Role: gatewayauth.RoleMember},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := gatewayauth.Authenticate(ctx, tc.md, gw)
			if !ok || got != tc.want {
				t.Fatalf("Authenticate() = (%+v, %v), want (%+v, true)", got, ok, tc.want)
			}
		})
	}

	rejected := []struct {
		name    string
		gateway forgeauth.Credentials
		md      metadata.MD
	}{
		{
			name:    "nil gateway credential",
			gateway: nil,
			md:      metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", "u1", "x-forge-user-role", "admin"),
		},
		{
			name:    "wrong bearer",
			gateway: gw,
			md:      metadata.Pairs("authorization", "Bearer other-token", "x-forge-user-id", "u1", "x-forge-user-role", "admin"),
		},
		{
			name:    "duplicate authorization",
			gateway: gw,
			md: metadata.Pairs(
				"authorization", "Bearer gateway-secret-token",
				"authorization", "Bearer gateway-secret-token",
				"x-forge-user-id", "u1",
				"x-forge-user-role", "admin",
			),
		},
		{
			name:    "missing user id",
			gateway: gw,
			md:      metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-role", "admin"),
		},
		{
			name:    "empty user id",
			gateway: gw,
			md:      metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", "", "x-forge-user-role", "admin"),
		},
		{
			name:    "oversized user id",
			gateway: gw,
			md:      metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", strings.Repeat("a", 65), "x-forge-user-role", "admin"),
		},
		{
			name:    "invalid user id characters",
			gateway: gw,
			md:      metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", "user/1", "x-forge-user-role", "admin"),
		},
		{
			name:    "duplicate user id",
			gateway: gw,
			md: metadata.Pairs(
				"authorization", "Bearer gateway-secret-token",
				"x-forge-user-id", "u1",
				"x-forge-user-id", "u2",
				"x-forge-user-role", "admin",
			),
		},
		{
			name:    "missing role",
			gateway: gw,
			md:      metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", "u1"),
		},
		{
			name:    "uppercase role",
			gateway: gw,
			md:      metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", "u1", "x-forge-user-role", "Admin"),
		},
		{
			name:    "unknown role",
			gateway: gw,
			md:      metadata.Pairs("authorization", "Bearer gateway-secret-token", "x-forge-user-id", "u1", "x-forge-user-role", "operator"),
		},
		{
			name:    "duplicate role",
			gateway: gw,
			md: metadata.Pairs(
				"authorization", "Bearer gateway-secret-token",
				"x-forge-user-id", "u1",
				"x-forge-user-role", "member",
				"x-forge-user-role", "admin",
			),
		},
	}

	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := gatewayauth.Authenticate(ctx, tc.md, tc.gateway); ok || got != (gatewayauth.Identity{}) {
				t.Fatalf("Authenticate() = (%+v, %v), want rejection", got, ok)
			}
		})
	}
}
