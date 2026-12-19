package createpr

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-flows/library/internal/gitref"
)

func parseMetadataOutput(stdout string) (parsedMetadata, error) {
	var meta parsedMetadata
	for raw := range strings.SplitSeq(stdout, "\n") {
		line := strings.TrimRight(raw, "\r")
		if line == "" {
			continue
		}
		if err := parseMetadataLine(&meta, line); err != nil {
			return parsedMetadata{}, err
		}
	}

	return meta, nil
}

func parseMetadataLine(meta *parsedMetadata, line string) error {
	switch {
	case strings.HasPrefix(line, markerAuthorName):
		val, err := decodeB64String(strings.TrimPrefix(line, markerAuthorName))
		if err != nil {
			return fmt.Errorf("%w: decode author name: %w", ErrInvalid, err)
		}
		meta.author.Name = strings.TrimSpace(val)
	case strings.HasPrefix(line, markerAuthorEmail):
		val, err := decodeB64String(strings.TrimPrefix(line, markerAuthorEmail))
		if err != nil {
			return fmt.Errorf("%w: decode author email: %w", ErrInvalid, err)
		}
		meta.author.Email = strings.TrimSpace(val)
	case strings.HasPrefix(line, markerAuthorTime):
		sec, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, markerAuthorTime)), 10, 64)
		if err == nil && sec > 0 {
			meta.author.When = time.Unix(sec, 0).UTC()
		}
	case strings.HasPrefix(line, markerMessageB64):
		val, err := decodeB64String(strings.TrimPrefix(line, markerMessageB64))
		if err != nil {
			return fmt.Errorf("%w: decode commit message: %w", ErrInvalid, err)
		}
		meta.message = val
	case strings.HasPrefix(line, markerEntry):
		entry, err := parseDiffEntryLine(strings.TrimPrefix(line, markerEntry))
		if err != nil {
			return err
		}
		meta.entries = append(meta.entries, entry)
	}

	return nil
}

func parseDiffEntryLine(rest string) (diffTreeEntry, error) {
	fields := strings.Fields(rest)
	if len(fields) != 5 {
		return diffTreeEntry{}, fmt.Errorf("%w: malformed sandbox diff entry %q", ErrInvalid, rest)
	}

	status, modeStr, oidStr, sizeStr, pathB64 := fields[0], fields[1], fields[2], fields[3], fields[4]
	if status != "A" && status != "M" && status != "D" && status != "T" {
		return diffTreeEntry{}, fmt.Errorf("%w: unsupported sandbox diff status %q", ErrInvalid, status)
	}

	var mode code.FileMode
	if status != "D" {
		parsedMode, err := code.ParseFileMode(modeStr)
		if err != nil {
			return diffTreeEntry{}, fmt.Errorf("%w: sandbox entry mode %q: %w", ErrInvalid, modeStr, err)
		}
		mode = parsedMode
	}

	normOID, ok := gitref.NormalizeCommitSHA(oidStr)
	if status != "D" && !ok {
		return diffTreeEntry{}, fmt.Errorf("%w: invalid sandbox object id %q", ErrInvalid, oidStr)
	}

	size, err := strconv.ParseInt(sizeStr, 10, 64)
	if err != nil || size < 0 {
		return diffTreeEntry{}, fmt.Errorf("%w: invalid sandbox blob size %q", ErrInvalid, sizeStr)
	}

	pathStr, err := decodeB64String(pathB64)
	if err != nil {
		return diffTreeEntry{}, fmt.Errorf("%w: decode sandbox path: %w", ErrInvalid, err)
	}

	return diffTreeEntry{
		status:  status,
		newMode: mode,
		newOID:  normOID,
		size:    size,
		path:    pathStr,
	}, nil
}

func parseBlobOutput(stdout string, dest map[string][]byte) error {
	for raw := range strings.SplitSeq(stdout, "\n") {
		line := strings.TrimRight(raw, "\r")
		if !strings.HasPrefix(line, markerBlob) {
			continue
		}
		rest := strings.TrimPrefix(line, markerBlob)
		oid, b64, ok := strings.Cut(rest, " ")
		if !ok {
			return fmt.Errorf("%w: malformed sandbox blob line", ErrInvalid)
		}
		normOID, ok := gitref.NormalizeCommitSHA(oid)
		if !ok {
			return fmt.Errorf("%w: invalid blob oid %q", ErrInvalid, oid)
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return fmt.Errorf("%w: decode blob %s: %w", ErrInvalid, normOID, err)
		}
		dest[normOID] = data
	}

	return nil
}

func buildFileChanges(entries []diffTreeEntry, blobs map[string][]byte) ([]code.FileChange, error) {
	out := make([]code.FileChange, 0, len(entries))
	for _, e := range entries {
		switch {
		case e.status == "D":
			out = append(out, code.FileChange{Path: e.path, Delete: true})
		case e.newMode == code.ModeSubmodule:
			out = append(out, code.FileChange{
				Path:      e.path,
				Mode:      code.ModeSubmodule,
				Submodule: code.OID(e.newOID),
			})
		default:
			data, ok := blobs[e.newOID]
			if !ok {
				return nil, fmt.Errorf("%w: missing sandbox blob %s for %q", ErrInvalid, e.newOID, e.path)
			}
			out = append(out, code.FileChange{
				Path:    e.path,
				Mode:    e.newMode,
				Content: data,
			})
		}
	}

	return out, nil
}

func decodeB64String(s string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return "", err
	}

	return string(b), nil
}
