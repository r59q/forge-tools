package authhttp

import (
	"net/http"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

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
	hasLocal, err := h.store.HasLocalCredential(r.Context(), verified.User.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"identities":       toIdentitiesJSON(list),
		"hasLocalPassword": hasLocal,
	})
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
	userID := r.PathValue("userId")
	list, err := h.store.ListIdentities(r.Context(), userID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	hasLocal, err := h.store.HasLocalCredential(r.Context(), userID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"identities":       toIdentitiesJSON(list),
		"hasLocalPassword": hasLocal,
	})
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
