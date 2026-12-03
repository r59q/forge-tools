package subscribers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"github.com/r59q/forge-tools/forge-chat/service/store"
)

// ReadLegacy builds a read-only registry from the optional ID-to-SHA-256 mapping.
func ReadLegacy(src io.Reader) (*Registry, error) {
	r := &Registry{}
	if src == nil {
		return r, nil
	}
	var records map[string]string
	dec := json.NewDecoder(src)
	if dec.Decode(&records) != nil || records == nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid subscriber registry")
	}
	r.subjects = make(map[[sha256.Size]byte]string, len(records))
	r.reserved = make(map[string]bool, len(records))
	for id, digest := range records {
		b, err := hex.DecodeString(digest)
		if !store.ValidID(id) || err != nil || len(b) != sha256.Size {
			return nil, errors.New("invalid subscriber record")
		}
		key := [sha256.Size]byte(b)
		if r.subjects[key] != "" {
			return nil, errors.New("subscriber credential must be unique")
		}
		r.subjects[key] = id
		r.reserved[id] = true
	}
	return r, nil
}
