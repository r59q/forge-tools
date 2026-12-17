package api

import (
	"context"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
	pb "github.com/r59q/forge-tools/forge-users/service/userspb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ListUserSessions lists active sessions for a user account.
func (s *Server) ListUserSessions(ctx context.Context, req *pb.ListUserSessionsRequest) (*pb.ListUserSessionsResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.ListUserSessionsResponse, error) {
		list, err := st.ListUserSessions(ctx, req.GetUserId())
		if err != nil {
			return nil, err
		}

		out := make([]*pb.Session, len(list))
		for i, sess := range list {
			out[i] = toProtoSession(sess)
		}

		return &pb.ListUserSessionsResponse{Sessions: out}, nil
	})
}

// RevokeSession revokes a single session by its non-secret session ID.
func (s *Server) RevokeSession(ctx context.Context, req *pb.RevokeSessionRequest) (*pb.RevokeSessionResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.RevokeSessionResponse, error) {
		if err := st.RevokeSessionByID(ctx, req.GetSessionId()); err != nil {
			return nil, err
		}

		return &pb.RevokeSessionResponse{}, nil
	})
}

// RevokeUserSessions revokes all active sessions belonging to a user.
func (s *Server) RevokeUserSessions(
	ctx context.Context,
	req *pb.RevokeUserSessionsRequest,
) (*pb.RevokeUserSessionsResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.RevokeUserSessionsResponse, error) {
		count, err := st.RevokeUserSessions(ctx, req.GetUserId())
		if err != nil {
			return nil, err
		}

		return &pb.RevokeUserSessionsResponse{RevokedCount: count}, nil
	})
}

// ListIdentities returns all external identities linked to a user account.
func (s *Server) ListIdentities(ctx context.Context, req *pb.ListIdentitiesRequest) (*pb.ListIdentitiesResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.ListIdentitiesResponse, error) {
		list, err := st.ListIdentities(ctx, req.GetUserId())
		if err != nil {
			return nil, err
		}

		out := make([]*pb.LinkedIdentity, len(list))
		for i, id := range list {
			out[i] = toProtoIdentity(id)
		}

		return &pb.ListIdentitiesResponse{Identities: out}, nil
	})
}

// GetUserByIdentity resolves the local user mapped to (provider_id, subject).
func (s *Server) GetUserByIdentity(
	ctx context.Context,
	req *pb.GetUserByIdentityRequest,
) (*pb.GetUserByIdentityResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.GetUserByIdentityResponse, error) {
		u, id, err := st.GetUserByIdentity(ctx, req.GetProviderId(), req.GetSubject())
		if err != nil {
			return nil, err
		}

		return &pb.GetUserByIdentityResponse{
			User:     toProtoUser(u),
			Identity: toProtoIdentity(id),
		}, nil
	})
}

// LinkIdentity attaches an external identity to an existing active user.
func (s *Server) LinkIdentity(ctx context.Context, req *pb.LinkIdentityRequest) (*pb.LinkIdentityResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.LinkIdentityResponse, error) {
		ext := req.GetIdentity()
		if ext == nil {
			return nil, users.ErrInvalid
		}

		linked, err := st.LinkIdentity(ctx, req.GetUserId(), users.ExternalIdentity{
			ProviderID:  ext.GetProviderId(),
			Subject:     ext.GetSubject(),
			Issuer:      ext.GetIssuer(),
			DisplayName: ext.GetDisplayName(),
			Login:       ext.GetLogin(),
			Email:       ext.GetEmail(),
		})
		if err != nil {
			return nil, err
		}

		return &pb.LinkIdentityResponse{Identity: toProtoIdentity(linked)}, nil
	})
}

// UnlinkIdentity removes an external identity from a user while preserving at
// least one linked external identity.
func (s *Server) UnlinkIdentity(ctx context.Context, req *pb.UnlinkIdentityRequest) (*pb.UnlinkIdentityResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.UnlinkIdentityResponse, error) {
		if err := st.UnlinkIdentity(ctx, req.GetUserId(), req.GetProviderId(), req.GetSubject()); err != nil {
			return nil, err
		}

		return &pb.UnlinkIdentityResponse{}, nil
	})
}

// CreateInvite creates a single-use, expiring, role-scoped registration invite.
func (s *Server) CreateInvite(ctx context.Context, req *pb.CreateInviteRequest) (*pb.CreateInviteResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.CreateInviteResponse, error) {
		var ttl time.Duration
		if req.GetTtl() != nil {
			ttl = req.GetTtl().AsDuration()
		}

		created, err := st.CreateInvite(ctx, users.CreateInviteInput{
			Role:      users.Role(req.GetRole()),
			TTL:       ttl,
			Note:      req.GetNote(),
			CreatedBy: req.GetCreatedBy(),
		})
		if err != nil {
			return nil, err
		}

		return &pb.CreateInviteResponse{
			Invite: toProtoInvite(created.Invite),
			Token:  created.Token,
		}, nil
	})
}

// ListInvites returns all invite records ordered by creation time descending.
func (s *Server) ListInvites(ctx context.Context, _ *pb.ListInvitesRequest) (*pb.ListInvitesResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.ListInvitesResponse, error) {
		list, err := st.ListInvites(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]*pb.Invite, len(list))
		for i, inv := range list {
			out[i] = toProtoInvite(inv)
		}

		return &pb.ListInvitesResponse{Invites: out}, nil
	})
}

// RevokeInvite revokes an unused invite by its ID.
func (s *Server) RevokeInvite(ctx context.Context, req *pb.RevokeInviteRequest) (*pb.RevokeInviteResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.RevokeInviteResponse, error) {
		if err := st.RevokeInvite(ctx, req.GetInviteId()); err != nil {
			return nil, err
		}

		return &pb.RevokeInviteResponse{}, nil
	})
}

// AddAllowlistEntry pre-approves an immutable external identity for login.
func (s *Server) AddAllowlistEntry(
	ctx context.Context,
	req *pb.AddAllowlistEntryRequest,
) (*pb.AddAllowlistEntryResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.AddAllowlistEntryResponse, error) {
		entry, err := st.AddAllowlistEntry(ctx, users.AddAllowlistInput{
			ProviderID: req.GetProviderId(),
			Subject:    req.GetSubject(),
			Issuer:     req.GetIssuer(),
			Role:       users.Role(req.GetRole()),
			Note:       req.GetNote(),
			CreatedBy:  req.GetCreatedBy(),
		})
		if err != nil {
			return nil, err
		}

		return &pb.AddAllowlistEntryResponse{Entry: toProtoAllowlist(entry)}, nil
	})
}

// ListAllowlist returns all configured allowlist entries.
func (s *Server) ListAllowlist(ctx context.Context, _ *pb.ListAllowlistRequest) (*pb.ListAllowlistResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.ListAllowlistResponse, error) {
		list, err := st.ListAllowlist(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]*pb.AllowlistEntry, len(list))
		for i, entry := range list {
			out[i] = toProtoAllowlist(entry)
		}

		return &pb.ListAllowlistResponse{Entries: out}, nil
	})
}

// RemoveAllowlistEntry deletes an allowlist entry by its ID.
func (s *Server) RemoveAllowlistEntry(
	ctx context.Context,
	req *pb.RemoveAllowlistEntryRequest,
) (*pb.RemoveAllowlistEntryResponse, error) {
	return callStore(s, ctx, func(ctx context.Context, st *users.Store) (*pb.RemoveAllowlistEntryResponse, error) {
		if err := st.RemoveAllowlistEntry(ctx, req.GetEntryId()); err != nil {
			return nil, err
		}

		return &pb.RemoveAllowlistEntryResponse{}, nil
	})
}

func toProtoProviders(list []users.ProviderInfo) []*pb.ProviderInfo {
	out := make([]*pb.ProviderInfo, len(list))
	for i, p := range list {
		out[i] = &pb.ProviderInfo{
			Id:          p.ID,
			Kind:        p.Kind,
			DisplayName: p.DisplayName,
		}
	}

	return out
}

func toProtoUser(u users.User) *pb.User {
	return &pb.User{
		Id:          u.ID,
		Role:        string(u.Role),
		Status:      string(u.Status),
		DisplayName: u.DisplayName,
		Login:       u.Login,
		Email:       u.Email,
		CreatedAt:   timestamppb.New(u.CreatedAt),
		UpdatedAt:   timestamppb.New(u.UpdatedAt),
	}
}

func toProtoSession(sess users.Session) *pb.Session {
	return &pb.Session{
		Id:        sess.ID,
		UserId:    sess.UserID,
		CreatedAt: timestamppb.New(sess.CreatedAt),
		ExpiresAt: timestamppb.New(sess.ExpiresAt),
		RevokedAt: optionalTimestamp(sess.RevokedAt),
	}
}

func toProtoIdentity(id users.LinkedIdentity) *pb.LinkedIdentity {
	return &pb.LinkedIdentity{
		Id:          id.ID,
		UserId:      id.UserID,
		ProviderId:  id.ProviderID,
		Subject:     id.Subject,
		Issuer:      id.Issuer,
		DisplayName: id.DisplayName,
		Login:       id.Login,
		Email:       id.Email,
		LinkedAt:    timestamppb.New(id.LinkedAt),
		LastLoginAt: optionalTimestamp(id.LastLoginAt),
	}
}

func toProtoInvite(inv users.Invite) *pb.Invite {
	return &pb.Invite{
		Id:           inv.ID,
		Role:         string(inv.Role),
		Note:         inv.Note,
		CreatedBy:    inv.CreatedBy,
		CreatedAt:    timestamppb.New(inv.CreatedAt),
		ExpiresAt:    timestamppb.New(inv.ExpiresAt),
		UsedAt:       optionalTimestamp(inv.UsedAt),
		UsedByUserId: inv.UsedByUserID,
		RevokedAt:    optionalTimestamp(inv.RevokedAt),
	}
}

func toProtoAllowlist(entry users.AllowlistEntry) *pb.AllowlistEntry {
	return &pb.AllowlistEntry{
		Id:         entry.ID,
		ProviderId: entry.ProviderID,
		Subject:    entry.Subject,
		Issuer:     entry.Issuer,
		Role:       string(entry.Role),
		Note:       entry.Note,
		CreatedBy:  entry.CreatedBy,
		CreatedAt:  timestamppb.New(entry.CreatedAt),
	}
}

func optionalTimestamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}

	return timestamppb.New(*t)
}
