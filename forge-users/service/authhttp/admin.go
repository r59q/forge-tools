package authhttp

import (
	"net/http"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

type statusJSON struct {
	Authenticated     bool           `json:"authenticated"`
	BootstrapRequired bool           `json:"bootstrapRequired"`
	Providers         []providerJSON `json:"providers"`
	User              *userJSON      `json:"user,omitempty"`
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

type sessionHandler func(w http.ResponseWriter, r *http.Request, verified users.VerifiedSession)

func (h *Handler) authenticateRequest(r *http.Request) (users.VerifiedSession, error) {
	cookie, err := r.Cookie(h.cookieName)
	if err != nil || cookie.Value == "" {
		return users.VerifiedSession{}, users.ErrInvalidSession
	}
	return h.store.VerifySession(r.Context(), cookie.Value)
}

func (h *Handler) withSession(next sessionHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		verified, err := h.authenticateRequest(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "unauthenticated")
			return
		}
		next(w, r, verified)
	}
}

func (h *Handler) withAdmin(next sessionHandler) http.HandlerFunc {
	return h.withSession(func(w http.ResponseWriter, r *http.Request, verified users.VerifiedSession) {
		if verified.User.Role != users.RoleAdmin {
			writeError(w, http.StatusForbidden, "admin_required")
			return
		}
		next(w, r, verified)
	})
}

func (h *Handler) handleListMyIdentities(w http.ResponseWriter, r *http.Request, verified users.VerifiedSession) {
	list, err := h.store.ListIdentities(r.Context(), verified.User.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"identities": toIdentitiesJSON(list)})
}

func (h *Handler) handleUnlinkMyIdentity(w http.ResponseWriter, r *http.Request, verified users.VerifiedSession) {
	var body struct {
		ProviderID string `json:"providerId"`
		Subject    string `json:"subject"`
	}
	if err := decodeStrictJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if err := h.store.UnlinkIdentity(r.Context(), verified.User.ID, body.ProviderID, body.Subject); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleAdminListUsers(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	list, err := h.store.ListUsers(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := make([]userJSON, len(list))
	for i, u := range list {
		out[i] = toUserJSON(u)
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

func (h *Handler) handleAdminGetUser(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	u, err := h.store.GetUser(r.Context(), r.PathValue("userId"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserJSON(u)})
}

func (h *Handler) handleAdminUpdateRole(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	var body struct {
		Role string `json:"role"`
	}
	if err := decodeStrictJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	u, err := h.store.UpdateUserRole(r.Context(), r.PathValue("userId"), users.Role(body.Role))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserJSON(u)})
}

func (h *Handler) handleAdminDisableUser(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	u, err := h.store.DisableUser(r.Context(), r.PathValue("userId"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserJSON(u)})
}

func (h *Handler) handleAdminEnableUser(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	u, err := h.store.EnableUser(r.Context(), r.PathValue("userId"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserJSON(u)})
}

func (h *Handler) handleAdminListSessions(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	list, err := h.store.ListUserSessions(r.Context(), r.PathValue("userId"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := make([]sessionJSON, len(list))
	for i, s := range list {
		out[i] = toSessionJSON(s)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (h *Handler) handleAdminRevokeUserSessions(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	count, err := h.store.RevokeUserSessions(r.Context(), r.PathValue("userId"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"revokedCount": count})
}

func (h *Handler) handleAdminRevokeSession(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	if err := h.store.RevokeSessionByID(r.Context(), r.PathValue("sessionId")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleAdminListIdentities(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	list, err := h.store.ListIdentities(r.Context(), r.PathValue("userId"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"identities": toIdentitiesJSON(list)})
}

func (h *Handler) handleAdminUnlinkIdentity(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	var body struct {
		ProviderID string `json:"providerId"`
		Subject    string `json:"subject"`
	}
	if err := decodeStrictJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if err := h.store.UnlinkIdentity(r.Context(), r.PathValue("userId"), body.ProviderID, body.Subject); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleAdminListInvites(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	list, err := h.store.ListInvites(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := make([]inviteJSON, len(list))
	for i, inv := range list {
		out[i] = toInviteJSON(inv)
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": out})
}

func (h *Handler) handleAdminCreateInvite(w http.ResponseWriter, r *http.Request, verified users.VerifiedSession) {
	var body struct {
		Role       string `json:"role"`
		TTLSeconds int64  `json:"ttlSeconds"`
		Note       string `json:"note"`
	}
	if err := decodeStrictJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	created, err := h.store.CreateInvite(r.Context(), users.CreateInviteInput{
		Role:      users.Role(body.Role),
		TTL:       time.Duration(body.TTLSeconds) * time.Second,
		Note:      body.Note,
		CreatedBy: verified.User.ID,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"invite": toInviteJSON(created.Invite),
		"token":  created.Token,
	})
}

func (h *Handler) handleAdminRevokeInvite(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	if err := h.store.RevokeInvite(r.Context(), r.PathValue("inviteId")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleAdminListAllowlist(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	list, err := h.store.ListAllowlist(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := make([]allowlistJSON, len(list))
	for i, entry := range list {
		out[i] = toAllowlistJSON(entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out})
}

func (h *Handler) handleAdminAddAllowlist(w http.ResponseWriter, r *http.Request, verified users.VerifiedSession) {
	var body struct {
		ProviderID string `json:"providerId"`
		Subject    string `json:"subject"`
		Issuer     string `json:"issuer"`
		Role       string `json:"role"`
		Note       string `json:"note"`
	}
	if err := decodeStrictJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	entry, err := h.store.AddAllowlistEntry(r.Context(), users.AddAllowlistInput{
		ProviderID: body.ProviderID,
		Subject:    body.Subject,
		Issuer:     body.Issuer,
		Role:       users.Role(body.Role),
		Note:       body.Note,
		CreatedBy:  verified.User.ID,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"entry": toAllowlistJSON(entry)})
}

func (h *Handler) handleAdminRemoveAllowlist(w http.ResponseWriter, r *http.Request, _ users.VerifiedSession) {
	if err := h.store.RemoveAllowlistEntry(r.Context(), r.PathValue("entryId")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
