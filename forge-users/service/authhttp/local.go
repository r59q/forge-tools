package authhttp

import (
	"net/http"

	"github.com/r59q/forge-tools/forge-users/library/users"
)

type localBootstrapRequest struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	DisplayName   string `json:"displayName"`
	Email         string `json:"email"`
	BootstrapCode string `json:"bootstrapCode"`
}

type localLoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type localRegisterRequest struct {
	InviteCode  string `json:"inviteCode"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
}

func (h *Handler) handleLocalBootstrap(w http.ResponseWriter, r *http.Request) {
	if hasSecretQueryParam(r.URL.Query()) {
		writeError(w, http.StatusBadRequest, "secret_in_query")
		return
	}

	var body localBootstrapRequest
	if err := decodeStrictJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	res, err := h.store.BootstrapLocalAdmin(r.Context(), users.LocalBootstrapInput{
		Username:      body.Username,
		Password:      body.Password,
		DisplayName:   body.DisplayName,
		Email:         body.Email,
		BootstrapCode: body.BootstrapCode,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}

	h.setSessionCookie(w, res.Session)
	writeJSON(w, http.StatusCreated, map[string]any{"user": toUserJSON(res.User)})
}

func (h *Handler) handleLocalLogin(w http.ResponseWriter, r *http.Request) {
	if hasSecretQueryParam(r.URL.Query()) {
		writeError(w, http.StatusBadRequest, "secret_in_query")
		return
	}

	var body localLoginRequest
	if err := decodeStrictJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	res, err := h.store.AuthenticateLocal(r.Context(), users.LocalLoginInput{
		Username: body.Username,
		Password: body.Password,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}

	h.setSessionCookie(w, res.Session)
	writeJSON(w, http.StatusOK, map[string]any{"user": toUserJSON(res.User)})
}

func (h *Handler) handleLocalRegister(w http.ResponseWriter, r *http.Request) {
	if hasSecretQueryParam(r.URL.Query()) {
		writeError(w, http.StatusBadRequest, "secret_in_query")
		return
	}

	var body localRegisterRequest
	if err := decodeStrictJSON(r.Body, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	res, err := h.store.RegisterLocalWithInvite(r.Context(), users.LocalRegisterInviteInput{
		InviteToken: body.InviteCode,
		Username:    body.Username,
		Password:    body.Password,
		DisplayName: body.DisplayName,
		Email:       body.Email,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}

	h.setSessionCookie(w, res.Session)
	writeJSON(w, http.StatusCreated, map[string]any{"user": toUserJSON(res.User)})
}
