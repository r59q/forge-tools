package linker

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

const maxCatalogNameBytes = 128

func (l Limits) resolve(fallback Limits) (Limits, error) {
	if l.MaxInputBytes < 0 || l.MaxInlineTargets < 0 || l.MaxEmittedLinks < 0 ||
		l.MaxExcerptBytes < 0 || l.MaxCatalogTargets < 0 || l.MaxCandidatesPerAnnotation < 0 {
		return Limits{}, fmt.Errorf("limits must be non-negative: %w", ErrInvalid)
	}
	defaults := DefaultLimits()
	resolved := Limits{
		MaxInputBytes:     pickPositive(l.MaxInputBytes, fallback.MaxInputBytes, defaults.MaxInputBytes),
		MaxInlineTargets:  pickPositive(l.MaxInlineTargets, fallback.MaxInlineTargets, defaults.MaxInlineTargets),
		MaxEmittedLinks:   pickPositive(l.MaxEmittedLinks, fallback.MaxEmittedLinks, defaults.MaxEmittedLinks),
		MaxExcerptBytes:   pickPositive(l.MaxExcerptBytes, fallback.MaxExcerptBytes, defaults.MaxExcerptBytes),
		MaxCatalogTargets: pickPositive(l.MaxCatalogTargets, fallback.MaxCatalogTargets, defaults.MaxCatalogTargets),
		MaxCandidatesPerAnnotation: pickPositive(
			l.MaxCandidatesPerAnnotation,
			fallback.MaxCandidatesPerAnnotation,
			defaults.MaxCandidatesPerAnnotation,
		),
	}
	if resolved.MaxExcerptBytes > contextmap.MaxExcerptBytes {
		resolved.MaxExcerptBytes = contextmap.MaxExcerptBytes
	}
	return resolved, nil
}

func pickPositive(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func validateCatalogName(name string) error {
	if name == "" || len(name) > maxCatalogNameBytes {
		return fmt.Errorf("catalog name must be 1 to %d bytes: %w", maxCatalogNameBytes, ErrInvalid)
	}
	if !utf8.ValidString(name) || strings.TrimSpace(name) != name || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("catalog name contains invalid characters: %w", ErrInvalid)
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("catalog name must not contain path separators: %w", ErrInvalid)
	}
	return nil
}

func validateTarget(target Target) error {
	if err := target.ID.Validate(); err != nil {
		return fmt.Errorf("target ID: %w: %w", err, ErrInvalid)
	}
	if !validOptionalUTF8(target.Title) || !validOptionalUTF8(target.WebURL) ||
		!validOptionalUTF8(target.Connection) || !validOptionalUTF8(target.Forge) ||
		!validOptionalUTF8(target.Repository) || !validOptionalUTF8(target.Checkout) ||
		!validOptionalUTF8(target.Source) {
		return fmt.Errorf("target contains invalid UTF-8 or NUL bytes: %w", ErrInvalid)
	}
	for i, alias := range target.Aliases {
		if !validOptionalUTF8(alias) {
			return fmt.Errorf("target alias %d contains invalid UTF-8 or NUL bytes: %w", i, ErrInvalid)
		}
	}
	for k, v := range target.Metadata {
		if !validOptionalUTF8(k) || !validOptionalUTF8(v) {
			return fmt.Errorf("target metadata contains invalid UTF-8 or NUL bytes: %w", ErrInvalid)
		}
	}
	return nil
}

func validOptionalUTF8(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, '\x00')
}

func normalizeRequest(req Request, baseLimits Limits) (Request, Limits, error) {
	limits, err := req.Limits.resolve(baseLimits)
	if err != nil {
		return Request{}, Limits{}, err
	}
	if len(req.Text) > limits.MaxInputBytes {
		return Request{}, Limits{}, fmt.Errorf("input length %d exceeds limit %d: %w", len(req.Text), limits.MaxInputBytes, ErrTooLarge)
	}
	if !validOptionalUTF8(req.Text) {
		return Request{}, Limits{}, fmt.Errorf("input text must be valid UTF-8 without NUL bytes: %w", ErrInvalid)
	}

	if err := normalizeRequestEnums(&req); err != nil {
		return Request{}, Limits{}, err
	}
	if req.Source != nil {
		if err := req.Source.ID.Validate(); err != nil {
			return Request{}, Limits{}, fmt.Errorf("source node: %w: %w", err, ErrInvalid)
		}
	}
	return req, limits, nil
}

func normalizeRequestEnums(req *Request) error {
	if req.InputMode == "" {
		req.InputMode = InputMarkdown
	}
	if req.InputMode != InputMarkdown && req.InputMode != InputPlain {
		return fmt.Errorf("unknown input mode %q: %w", req.InputMode, ErrInvalid)
	}

	if req.OccurrencePolicy == "" {
		req.OccurrencePolicy = OccurrenceExplicitAllImplicitFirst
	}
	switch req.OccurrencePolicy {
	case OccurrenceExplicitAllImplicitFirst, OccurrenceAll, OccurrenceFirst:
	default:
		return fmt.Errorf("unknown occurrence policy %q: %w", req.OccurrencePolicy, ErrInvalid)
	}

	if req.OutputFormat == "" {
		req.OutputFormat = FormatMarkdown
	}
	switch req.OutputFormat {
	case FormatMarkdown, FormatWikilink, FormatHTML, FormatAnnotationsOnly:
	case FormatTemplate:
		if req.LinkTemplate == "" && req.RenderLink == nil {
			return fmt.Errorf("template output format requires LinkTemplate or RenderLink: %w", ErrInvalid)
		}
	default:
		return fmt.Errorf("unknown output format %q: %w", req.OutputFormat, ErrInvalid)
	}

	if req.DestinationMode == "" {
		req.DestinationMode = DestinationCanonical
	}
	switch req.DestinationMode {
	case DestinationCanonical, DestinationWebURL, DestinationTemplate:
	default:
		return fmt.Errorf("unknown destination mode %q: %w", req.DestinationMode, ErrInvalid)
	}
	return nil
}

func (req Request) wrapInlineCode() bool {
	if req.WrapInlineCode == nil {
		return true
	}
	return *req.WrapInlineCode
}
