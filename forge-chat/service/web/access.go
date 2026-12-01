package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
	"google.golang.org/grpc/metadata"
)

const (
	proofHeader    = "X-Forge-Subscriber-Token" // Browser proof, consumed locally.
	subscriberID   = "X-Forge-Subscriber"       // Verified assertions for Agents.
	operatorHeader = "X-Forge-Operator"
)

// Delegation enables operator setup and subscriber-bound Agents calls.
type Delegation struct {
	Operator    forgeauth.Credentials
	Token       forgeauth.Credentials
	subscribers map[[sha256.Size]byte]string
}

// LoadSubscribers reads stable subject IDs and SHA-256 token digests from JSON at startup.
func (d *Delegation) LoadSubscribers(r io.Reader) error {
	var records map[string]string
	dec := json.NewDecoder(r)
	if dec.Decode(&records) != nil || records == nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid subscriber registry")
	}
	subjects := make(map[[sha256.Size]byte]string, len(records))
	for id, digest := range records {
		b, err := hex.DecodeString(digest)
		if !store.ValidID(id) || err != nil || len(b) != sha256.Size {
			return errors.New("invalid subscriber record")
		}
		key := [sha256.Size]byte(b)
		if subjects[key] != "" {
			return errors.New("subscriber credential must be unique")
		}
		subjects[key] = id
	}
	d.subscribers = subjects
	return nil
}

func (d *Delegation) subscriber(h http.Header) (string, bool) {
	values := h.Values(proofHeader)
	if len(values) == 0 {
		return "", true
	}
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	id := d.subscribers[sha256.Sum256([]byte(values[0]))]
	return id, id != ""
}

func authorized(r *http.Request, token forgeauth.Credentials) bool {
	ctx := metadata.NewIncomingContext(r.Context(), metadata.MD{"authorization": r.Header.Values("Authorization")})
	return token != nil && servicekit.Authorize(ctx, token) == nil
}

func authorize(token forgeauth.Credentials, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, token) {
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
