package authhttp

import (
	"crypto/subtle"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

type loginStartRequest struct {
	BootstrapCode string `json:"bootstrapCode"`
	InviteCode    string `json:"inviteCode"`
	Intent        string `json:"intent"`
	Link          bool   `json:"link"`
	RedirectTo    string `json:"redirectTo"`
}

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	required, err := h.store.BootstrapRequired(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	codeRequired, err := h.store.BootstrapCodeRequired(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}

	resp := statusJSON{
		Authenticated:         false,
		BootstrapRequired:     required,
		BootstrapCodeRequired: codeRequired,
		LocalAuthEnabled:      true,
		Providers:             toProvidersJSON(h.store.Providers()),
	}

	if cookie, err := r.Cookie(h.cookieName); err == nil && cookie.Value != "" {
		if verified, verifyErr := h.store.VerifySession(r.Context(), cookie.Value); verifyErr == nil {
			u := toUserJSON(verified.User)
			resp.Authenticated = true
			resp.User = &u
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleLoginStart(w http.ResponseWriter, r *http.Request) {
	if h.publicURL == "" {
		writeError(w, http.StatusServiceUnavailable, "public_url_not_configured")
		return
	}
	if hasSecretQueryParam(r.URL.Query()) {
		writeError(w, http.StatusBadRequest, "secret_in_query")
		return
	}

	providerID := r.PathValue("provider")
	if !users.ValidProviderID(providerID) {
		writeError(w, http.StatusNotFound, "not_found")
		return
	}

	reqBody, err := parseLoginStartRequest(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	startIn, errStatus, errCode := h.buildStartAuthInput(r, providerID, reqBody)
	if errStatus != 0 {
		writeError(w, errStatus, errCode)
		return
	}

	started, err := h.store.StartAuth(r.Context(), startIn)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	h.setFlowCookie(w, providerID, started.State, started.ExpiresAt)
	writeJSON(w, http.StatusOK, map[string]string{
		"authUrl":   started.AuthURL,
		"expiresAt": started.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (h *Handler) handleCallback(w http.ResponseWriter, r *http.Request) {
	providerID := r.PathValue("provider")
	if !users.ValidProviderID(providerID) {
		h.clearFlowCookie(w)
		h.writeCallbackError(w, r, http.StatusNotFound, "not_found")
		return
	}

	q := r.URL.Query()
	if q.Get("error") != "" {
		h.clearFlowCookie(w)
		h.writeCallbackError(w, r, http.StatusBadRequest, "provider_error")
		return
	}

	state := q.Get("state")
	code := q.Get("code")
	if state == "" || code == "" {
		h.clearFlowCookie(w)
		h.writeCallbackError(w, r, http.StatusBadRequest, "invalid_callback")
		return
	}

	if !h.verifyFlowCookie(r, providerID, state) {
		h.writeCallbackError(w, r, http.StatusForbidden, "invalid_flow_cookie")
		return
	}

	h.clearFlowCookie(w)

	completed, err := h.store.CompleteAuth(r.Context(), users.CompleteAuthInput{
		State: state,
		Code:  code,
	})
	if err != nil {
		status, errCode := mapStoreError(err)
		h.writeCallbackError(w, r, status, errCode)
		return
	}

	if completed.Session != nil {
		h.setSessionCookie(w, *completed.Session)
	}

	target := sanitizeRedirectTarget(completed.RedirectTarget)
	redirectLocation := target
	if h.publicURL != "" {
		redirectLocation = h.publicURL + target
	}
	http.Redirect(w, r, redirectLocation, http.StatusSeeOther)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(h.cookieName); err == nil && cookie.Value != "" {
		if revokeErr := h.store.RevokeSession(r.Context(), cookie.Value); revokeErr != nil && !errors.Is(revokeErr, users.ErrNotFound) {
			writeStoreError(w, revokeErr)
			return
		}
	}

	h.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) verifyFlowCookie(r *http.Request, providerID, state string) bool {
	cookie, err := r.Cookie(h.flowCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	expected := flowCookieDigest(providerID, state)
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(expected)) == 1
}

func (h *Handler) buildStartAuthInput(
	r *http.Request,
	providerID string,
	req loginStartRequest,
) (users.StartAuthInput, int, string) {
	intent, targetUserID, status, code := h.resolveLoginIntent(r, req)
	if status != 0 {
		return users.StartAuthInput{}, status, code
	}

	redirectTarget := sanitizeRedirectTarget(req.RedirectTo)
	if req.RedirectTo != "" && redirectTarget != req.RedirectTo {
		return users.StartAuthInput{}, http.StatusBadRequest, "invalid_redirect"
	}

	return users.StartAuthInput{
		ProviderID:     providerID,
		Intent:         intent,
		TargetUserID:   targetUserID,
		BootstrapCode:  req.BootstrapCode,
		InviteToken:    req.InviteCode,
		RedirectURI:    h.publicURL + "/auth/callback/" + url.PathEscape(providerID),
		RedirectTarget: redirectTarget,
	}, 0, ""
}

func (h *Handler) resolveLoginIntent(r *http.Request, req loginStartRequest) (users.FlowIntent, string, int, string) {
	hasBootstrap := req.BootstrapCode != ""
	wantBootstrap := hasBootstrap || req.Intent == string(users.FlowIntentBootstrap)
	hasInvite := req.InviteCode != ""
	wantLink := req.Link || req.Intent == string(users.FlowIntentLink)

	count := 0
	if wantBootstrap {
		count++
	}
	if hasInvite {
		count++
	}
	if wantLink {
		count++
	}
	if count > 1 {
		return "", "", http.StatusBadRequest, "conflicting_intent"
	}

	switch {
	case wantBootstrap:
		if req.Intent != "" && req.Intent != string(users.FlowIntentBootstrap) {
			return "", "", http.StatusBadRequest, "conflicting_intent"
		}
		return users.FlowIntentBootstrap, "", 0, ""
	case hasInvite:
		if req.Intent != "" && req.Intent != string(users.FlowIntentInvite) {
			return "", "", http.StatusBadRequest, "conflicting_intent"
		}
		return users.FlowIntentInvite, "", 0, ""
	case wantLink:
		verified, err := h.authenticateRequest(r)
		if err != nil {
			return "", "", http.StatusUnauthorized, "unauthenticated"
		}
		return users.FlowIntentLink, verified.User.ID, 0, ""
	case req.Intent == "" || req.Intent == string(users.FlowIntentLogin):
		return users.FlowIntentLogin, "", 0, ""
	default:
		return "", "", http.StatusBadRequest, "invalid_intent"
	}
}

func parseLoginStartRequest(r *http.Request) (loginStartRequest, error) {
	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		return parseOptionalJSONLogin(r.Body)
	}

	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return loginStartRequest{}, err
	}

	switch mediaType {
	case "application/json":
		return parseOptionalJSONLogin(r.Body)
	case "application/x-www-form-urlencoded":
		if err := r.ParseForm(); err != nil {
			return loginStartRequest{}, err
		}
		return parseFormLogin(r.PostForm), nil
	default:
		return loginStartRequest{}, errors.New("unsupported media type")
	}
}

func parseOptionalJSONLogin(body io.Reader) (loginStartRequest, error) {
	var req loginStartRequest
	err := decodeStrictJSON(body, &req)
	if errors.Is(err, io.EOF) {
		return loginStartRequest{}, nil
	}
	return req, err
}

func parseFormLogin(values url.Values) loginStartRequest {
	bootstrapCode := values.Get("bootstrapCode")
	if bootstrapCode == "" {
		bootstrapCode = values.Get("bootstrap_code")
	}
	inviteCode := values.Get("inviteCode")
	if inviteCode == "" {
		inviteCode = values.Get("invite_code")
	}
	redirectTo := values.Get("redirectTo")
	if redirectTo == "" {
		redirectTo = values.Get("redirect_to")
	}
	linkRaw := strings.ToLower(strings.TrimSpace(values.Get("link")))
	return loginStartRequest{
		BootstrapCode: bootstrapCode,
		InviteCode:    inviteCode,
		Intent:        strings.TrimSpace(values.Get("intent")),
		Link:          linkRaw == "true" || linkRaw == "1",
		RedirectTo:    redirectTo,
	}
}

func hasSecretQueryParam(q url.Values) bool {
	for _, key := range []string{"bootstrapCode", "bootstrap_code", "inviteCode", "invite_code", "password", "token"} {
		if q.Has(key) {
			return true
		}
	}
	return false
}

func sanitizeRedirectTarget(raw string) string {
	if raw == "" {
		return "/"
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.Contains(raw, "\\") {
		return "/"
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "/"
		}
	}
	return raw
}

func (h *Handler) writeCallbackError(w http.ResponseWriter, r *http.Request, status int, code string) {
	if h.publicURL != "" && acceptsHTML(r) {
		redirectURL := h.publicURL + "/?authError=" + url.QueryEscape(code)
		http.Redirect(w, r, redirectURL, http.StatusSeeOther)
		return
	}
	writeError(w, status, code)
}

func acceptsHTML(r *http.Request) bool {
	for _, header := range r.Header.Values("Accept") {
		for part := range strings.SplitSeq(header, ",") {
			mediaType, params, err := mime.ParseMediaType(part)
			if err != nil || mediaType != "text/html" {
				continue
			}
			if q, ok := params["q"]; ok && isZeroQuality(q) {
				continue
			}
			return true
		}
	}
	return false
}

func isZeroQuality(raw string) bool {
	if raw == "" {
		return false
	}
	hasDigit := false
	for i := range len(raw) {
		switch raw[i] {
		case '0':
			hasDigit = true
		case '.':
		default:
			return false
		}
	}
	return hasDigit
}
