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

type enrolledSubscriber struct {
	SubscriberID    string `json:"subscriberId"`
	SubscriberToken string `json:"subscriberToken"`
}

func (d *Delegation) subscriberRoutes(mux *http.ServeMux, chat forgeauth.Credentials) {
	operatorOnly := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			switch d.identify(r, chat).kind {
			case callerOperator, callerGatewayAdmin:
				next(w, r)
			case callerGatewayMember:
				http.Error(w, "Operator access required", http.StatusForbidden)
			default:
				http.Error(w, "Authentication required", http.StatusUnauthorized)
			}
		}
	}
	mux.HandleFunc("POST /v1/subscribers", operatorOnly(d.enrollSubscriber))
	mux.HandleFunc("POST /v1/subscriber-invites", operatorOnly(d.issueInvite))
	mux.HandleFunc("POST /v1/subscriber-invites/redeem", func(w http.ResponseWriter, r *http.Request) {
		switch d.identify(r, chat).kind {
		case callerChat, callerOperator, callerGatewayAdmin, callerGatewayMember:
			d.redeemInvite(w, r)
		default:
			http.Error(w, "Authentication required", http.StatusUnauthorized)
		}
	})
}

func (d *Delegation) enrollSubscriber(w http.ResponseWriter, r *http.Request) {
	if !canonicalEnrollmentRequest(w, r) {
		return
	}
	id, ok := optionalSubscriberID(r.Body)
	if !ok {
		http.Error(w, "Invalid enrollment request", http.StatusBadRequest)
		return
	}
	if d.Subscribers == nil {
		http.Error(w, enrollmentUnavailable, http.StatusServiceUnavailable)
		return
	}
	enrolledID, token, err := d.Subscribers.Enroll(r.Context(), id)
	enrollmentReply(w, enrolledSubscriber{SubscriberID: enrolledID, SubscriberToken: token}, err)
}

func (d *Delegation) issueInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := d.inviteRequest(w, r, "subscriberId")
	if !ok {
		return
	}
	code, _, err := d.Subscribers.Issue(r.Context(), id)
	enrollmentReply(w, map[string]string{"inviteCode": code}, err)
}

func (d *Delegation) redeemInvite(w http.ResponseWriter, r *http.Request) {
	code, ok := d.inviteRequest(w, r, "inviteCode")
	if !ok {
		return
	}
	token, err := d.Subscribers.Redeem(r.Context(), code)
	enrollmentReply(w, map[string]string{"subscriberToken": token}, err)
}

func canonicalEnrollmentRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.RawPath != "" {
		http.NotFound(w, r)
		return false
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return false
	}
	return true
}

func (d *Delegation) inviteRequest(w http.ResponseWriter, r *http.Request, field string) (string, bool) {
	if !canonicalEnrollmentRequest(w, r) {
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

// Accept an empty body, an empty object, or an object with only a nonempty subscriberId.
func optionalSubscriberID(body io.Reader) (string, bool) {
	decoder := json.NewDecoder(body)
	token, err := decoder.Token()
	if errors.Is(err, io.EOF) {
		return "", true
	}
	if err != nil || token != json.Delim('{') {
		return "", false
	}
	token, err = decoder.Token()
	if err != nil {
		return "", false
	}
	if token == json.Delim('}') {
		_, err = decoder.Token()
		return "", errors.Is(err, io.EOF)
	}
	if token != "subscriberId" {
		return "", false
	}
	return readClosingString(decoder)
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
	return readClosingString(decoder)
}

func readClosingString(decoder *json.Decoder) (string, bool) {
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

func enrollmentReply(w http.ResponseWriter, body any, err error) {
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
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
