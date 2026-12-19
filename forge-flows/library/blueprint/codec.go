package blueprint

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v3"
)

// ErrInvalid wraps every error reported for an invalid or malformed blueprint.
var ErrInvalid = errors.New("blueprint: invalid definition")

// Parse decodes a YAML or JSON blueprint definition and validates it.
// Unknown fields are rejected so typos, live state and credentials cannot
// slip into reusable blueprint files.
func Parse(data []byte) (*Blueprint, error) {
	return Read(bytes.NewReader(data))
}

// Read decodes a YAML or JSON blueprint definition from r and validates it.
func Read(r io.Reader) (*Blueprint, error) {
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)

	var bp Blueprint
	if err := dec.Decode(&bp); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: empty definition", ErrInvalid)
		}

		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected trailing document", ErrInvalid)
	}

	if err := bp.Validate(); err != nil {
		return nil, err
	}

	return &bp, nil
}

// YAML validates b and encodes it as YAML with two-space indentation.
func (b *Blueprint) YAML() ([]byte, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)

	if err := enc.Encode(b); err != nil {
		_ = enc.Close()
		return nil, err
	}

	if err := enc.Close(); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// JSON validates b and encodes it as indented JSON with a trailing newline.
func (b *Blueprint) JSON() ([]byte, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}

	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return nil, err
	}

	return append(raw, '\n'), nil
}
