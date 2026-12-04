package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/r59q/forge-tools/forge-chat/service/subscribers"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const enrollmentUnavailable = "Subscriber enrollment unavailable"

func (d *Delegation) inviteRoutes(mux *http.ServeMux, chat forgeauth.Credentials) {
	mux.HandleFunc("POST /v1/subscriber-invites", func(w http.ResponseWriter, r *http.Request) {
		// Like provider setup, never give the chat bearer operator authority.
		if authorized(r, chat) || !authorized(r, d.Operator) {
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		d.issueInvite(w, r)
	})
	mux.HandleFunc("POST /v1/subscriber-invites/redeem", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, chat) && !authorized(r, d.Operator) {
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		d.redeemInvite(w, r)
	})
}

func (d *Delegation) issueInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := d.inviteRequest(w, r, "subscriberId")
	if !ok {
		return
	}
	code, _, err := d.Subscribers.Issue(r.Context(), id)
	inviteReply(w, "inviteCode", code, err)
}

func (d *Delegation) redeemInvite(w http.ResponseWriter, r *http.Request) {
	code, ok := d.inviteRequest(w, r, "inviteCode")
	if !ok {
		return
	}
	token, err := d.Subscribers.Redeem(r.Context(), code)
	inviteReply(w, "subscriberToken", token, err)
}

func (d *Delegation) inviteRequest(w http.ResponseWriter, r *http.Request, field string) (string, bool) {
	if r.URL.RawPath != "" {
		http.NotFound(w, r)
		return "", false
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return "", false
	}
	value, ok := inviteValue(r.Body, field)
	if !ok {
		http.Error(w, "Invalid enrollment request", http.StatusBadRequest)
		return "", false
	}
	if d.Subscribers == nil {
		http.Error(w, enrollmentUnavailable, http.StatusServiceUnavailable)
		return "", false
	}
	return value, true
}

// Accept exactly one field, so neither repeated values nor a second object can
// change the ID or code selected by the request.
func inviteValue(body io.Reader, field string) (string, bool) {
	decoder := json.NewDecoder(body)
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return "", false
	}
	if token, err := decoder.Token(); err != nil || token != field {
		return "", false
	}
	var value string
	if err := decoder.Decode(&value); err != nil || value == "" {
		return "", false
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return "", false
	}
	_, err := decoder.Token()
	return value, errors.Is(err, io.EOF)
}

func inviteReply(w http.ResponseWriter, field, secret string, err error) {
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{field: secret})
	case errors.Is(err, subscribers.ErrInvalidID):
		http.Error(w, "Invalid subscriber ID", http.StatusBadRequest)
	case errors.Is(err, subscribers.ErrConflict):
		http.Error(w, "Subscriber ID already reserved", http.StatusConflict)
	case errors.Is(err, subscribers.ErrInvite):
		http.Error(w, "Invalid subscriber invite", http.StatusBadRequest)
	default:
		http.Error(w, enrollmentUnavailable, http.StatusServiceUnavailable)
	}
}
