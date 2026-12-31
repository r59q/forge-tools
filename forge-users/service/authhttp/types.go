package authhttp

import (
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

type statusJSON struct {
	Authenticated         bool           `json:"authenticated"`
	BootstrapRequired     bool           `json:"bootstrapRequired"`
	BootstrapCodeRequired bool           `json:"bootstrapCodeRequired"`
	LocalAuthEnabled      bool           `json:"localAuthEnabled"`
	Providers             []providerJSON `json:"providers"`
	User                  *userJSON      `json:"user,omitempty"`
}

type providerJSON struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	DisplayName string `json:"displayName"`
}

type userJSON struct {
	ID          string `json:"id"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	DisplayName string `json:"displayName"`
	Login       string `json:"login"`
	Email       string `json:"email"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

type sessionJSON struct {
	ID        string  `json:"id"`
	UserID    string  `json:"userId"`
	CreatedAt string  `json:"createdAt"`
	ExpiresAt string  `json:"expiresAt"`
	RevokedAt *string `json:"revokedAt,omitempty"`
}

type identityJSON struct {
	ID          string  `json:"id"`
	UserID      string  `json:"userId"`
	ProviderID  string  `json:"providerId"`
	Subject     string  `json:"subject"`
	Issuer      string  `json:"issuer"`
	DisplayName string  `json:"displayName"`
	Login       string  `json:"login"`
	Email       string  `json:"email"`
	LinkedAt    string  `json:"linkedAt"`
	LastLoginAt *string `json:"lastLoginAt,omitempty"`
}

type inviteJSON struct {
	ID           string  `json:"id"`
	Role         string  `json:"role"`
	Note         string  `json:"note"`
	CreatedBy    string  `json:"createdBy"`
	CreatedAt    string  `json:"createdAt"`
	ExpiresAt    string  `json:"expiresAt"`
	UsedAt       *string `json:"usedAt,omitempty"`
	UsedByUserID string  `json:"usedByUserId,omitempty"`
	RevokedAt    *string `json:"revokedAt,omitempty"`
}

type allowlistJSON struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerId"`
	Subject    string `json:"subject"`
	Issuer     string `json:"issuer"`
	Role       string `json:"role"`
	Note       string `json:"note"`
	CreatedBy  string `json:"createdBy"`
	CreatedAt  string `json:"createdAt"`
}

func toProvidersJSON(list []users.ProviderInfo) []providerJSON {
	out := make([]providerJSON, len(list))
	for i, p := range list {
		out[i] = providerJSON{
			ID:          p.ID,
			Kind:        p.Kind,
			DisplayName: p.DisplayName,
		}
	}
	return out
}

func toUserJSON(u users.User) userJSON {
	return userJSON{
		ID:          u.ID,
		Role:        string(u.Role),
		Status:      string(u.Status),
		DisplayName: u.DisplayName,
		Login:       u.Login,
		Email:       u.Email,
		CreatedAt:   u.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:   u.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func toSessionJSON(s users.Session) sessionJSON {
	return sessionJSON{
		ID:        s.ID,
		UserID:    s.UserID,
		CreatedAt: s.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt: s.ExpiresAt.UTC().Format(time.RFC3339),
		RevokedAt: formatOptionalTime(s.RevokedAt),
	}
}

func toIdentitiesJSON(list []users.LinkedIdentity) []identityJSON {
	out := make([]identityJSON, len(list))
	for i, id := range list {
		out[i] = identityJSON{
			ID:          id.ID,
			UserID:      id.UserID,
			ProviderID:  id.ProviderID,
			Subject:     id.Subject,
			Issuer:      id.Issuer,
			DisplayName: id.DisplayName,
			Login:       id.Login,
			Email:       id.Email,
			LinkedAt:    id.LinkedAt.UTC().Format(time.RFC3339),
			LastLoginAt: formatOptionalTime(id.LastLoginAt),
		}
	}
	return out
}

func toInviteJSON(inv users.Invite) inviteJSON {
	return inviteJSON{
		ID:           inv.ID,
		Role:         string(inv.Role),
		Note:         inv.Note,
		CreatedBy:    inv.CreatedBy,
		CreatedAt:    inv.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt:    inv.ExpiresAt.UTC().Format(time.RFC3339),
		UsedAt:       formatOptionalTime(inv.UsedAt),
		UsedByUserID: inv.UsedByUserID,
		RevokedAt:    formatOptionalTime(inv.RevokedAt),
	}
}

func toAllowlistJSON(entry users.AllowlistEntry) allowlistJSON {
	return allowlistJSON{
		ID:         entry.ID,
		ProviderID: entry.ProviderID,
		Subject:    entry.Subject,
		Issuer:     entry.Issuer,
		Role:       string(entry.Role),
		Note:       entry.Note,
		CreatedBy:  entry.CreatedBy,
		CreatedAt:  entry.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func formatOptionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}
