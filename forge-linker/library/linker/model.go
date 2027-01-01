// Package linker scans Markdown and plain text for mentions of forge entities and
// concepts, returning structured annotations, formatted linked text, and optional
// forge-context backlink updates.
package linker

import (
	"context"
	"errors"
	"time"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
)

// Sentinel errors returned by linker operations. Match with errors.Is.
var (
	// ErrInvalid reports malformed input text, targets, scopes, templates, or options.
	ErrInvalid = errors.New("linker: invalid request")
	// ErrTooLarge reports input text or inline target counts exceeding configured limits.
	ErrTooLarge = errors.New("linker: limit exceeded")
	// ErrNotFound reports a missing catalog.
	ErrNotFound = errors.New("linker: catalog not found")
	// ErrExists reports a catalog name that already exists.
	ErrExists = errors.New("linker: catalog already exists")
	// ErrCatalogFull reports a catalog write that would exceed the catalog target limit.
	ErrCatalogFull = errors.New("linker: catalog target limit exceeded")
	// ErrStorage reports an underlying catalog storage failure.
	ErrStorage = errors.New("linker: storage failed")
)

// InputMode controls how the scanner interprets the input text.
type InputMode string

const (
	// InputMarkdown skips fenced code blocks, raw URLs, HTML tags, and existing Markdown links.
	InputMarkdown InputMode = "markdown"
	// InputPlain treats the input as plain text without Markdown-specific skipping.
	InputPlain InputMode = "plain"
)

// OccurrencePolicy controls how repeated mentions of the same target are linked.
type OccurrencePolicy string

const (
	// OccurrenceExplicitAllImplicitFirst links every explicit ref and only the first implicit mention per target.
	OccurrenceExplicitAllImplicitFirst OccurrencePolicy = "explicit_all_implicit_first"
	// OccurrenceAll links every resolved mention.
	OccurrenceAll OccurrencePolicy = "all"
	// OccurrenceFirst links only the first resolved mention of each target.
	OccurrenceFirst OccurrencePolicy = "first"
)

// OutputFormat controls how resolved links are rendered into text.
type OutputFormat string

const (
	// FormatMarkdown renders links as Markdown [text](destination).
	FormatMarkdown OutputFormat = "markdown"
	// FormatWikilink renders links as Obsidian-style [[destination|text]].
	FormatWikilink OutputFormat = "wikilink"
	// FormatHTML renders HTML-escaped text with <a href="..."> elements.
	FormatHTML OutputFormat = "html"
	// FormatTemplate renders each link using Request.LinkTemplate.
	FormatTemplate OutputFormat = "template"
	// FormatAnnotationsOnly omits rendered text and returns only structured annotations.
	FormatAnnotationsOnly OutputFormat = "annotations_only"
)

// DestinationMode controls how link destinations are built from resolved targets.
type DestinationMode string

const (
	// DestinationCanonical uses canonical forge:// URIs.
	DestinationCanonical DestinationMode = "canonical"
	// DestinationWebURL uses Target.WebURL when present, falling back to canonical forge:// URIs.
	DestinationWebURL DestinationMode = "web_url"
	// DestinationTemplate expands per-kind Request.URLTemplates, falling back to WebURL or forge:// URIs.
	DestinationTemplate DestinationMode = "template"
)

// AnnotationStatus classifies whether a match resolved uniquely or remained ambiguous.
type AnnotationStatus string

const (
	// StatusResolved indicates one target won resolution and was rendered as a link.
	StatusResolved AnnotationStatus = "resolved"
	// StatusAmbiguous indicates multiple equally ranked targets matched; text is left unlinked.
	StatusAmbiguous AnnotationStatus = "ambiguous"
)

// SegmentKind classifies a linkable slice produced by the input scanner.
type SegmentKind string

const (
	// SegmentProse is normal linkable text.
	SegmentProse SegmentKind = "prose"
	// SegmentInlineCode is a single-token inline code span in Markdown mode.
	SegmentInlineCode SegmentKind = "inline_code"
	// SegmentWikilink is a [[target]] or [[target|label]] wikilink expression.
	SegmentWikilink SegmentKind = "wikilink"
)

// Limits bound the work and output size of a single link request or catalog update.
// Zero fields use DefaultLimits().
type Limits struct {
	// MaxInputBytes is the largest accepted input text in UTF-8 bytes.
	MaxInputBytes int `json:"maxInputBytes"`
	// MaxInlineTargets is the largest accepted inline target slice.
	MaxInlineTargets int `json:"maxInlineTargets"`
	// MaxEmittedLinks is the maximum number of resolved links emitted in one request.
	MaxEmittedLinks int `json:"maxEmittedLinks"`
	// MaxExcerptBytes bounds excerpt length in UTF-8 bytes (capped at contextmap.MaxExcerptBytes).
	MaxExcerptBytes int `json:"maxExcerptBytes"`
	// MaxCatalogTargets bounds total targets stored in a single named catalog.
	MaxCatalogTargets int `json:"maxCatalogTargets"`
	// MaxCandidatesPerAnnotation caps candidates returned on an ambiguous annotation.
	MaxCandidatesPerAnnotation int `json:"maxCandidatesPerAnnotation"`
}

// DefaultLimits returns the default resource limits for linking and catalogs.
func DefaultLimits() Limits {
	return Limits{
		MaxInputBytes:              1 << 20,
		MaxInlineTargets:           10000,
		MaxEmittedLinks:            1000,
		MaxExcerptBytes:            240,
		MaxCatalogTargets:          100000,
		MaxCandidatesPerAnnotation: 10,
	}
}

// BoolPtr returns a pointer to value for optional boolean request fields.
func BoolPtr(value bool) *bool {
	return &value
}

// Target describes one linkable forge entity or concept.
type Target struct {
	// ID is the canonical forge-context identity. Required.
	ID contextmap.NodeID `json:"id"`
	// Title is the display label of the entity.
	Title string `json:"title,omitempty"`
	// Aliases are additional phrases or names that match this target.
	Aliases []string `json:"aliases,omitempty"`
	// WebURL is an optional native forge web URL for web_url destination mode.
	WebURL string `json:"webUrl,omitempty"`
	// Connection is the stable forge connection ID.
	Connection string `json:"connection,omitempty"`
	// Forge is the forge flavor ("github", "gitlab", "forgejo") used for #N vs !N rules.
	Forge string `json:"forge,omitempty"`
	// Repository is the owner/repo path (e.g., "r59q/forge-tools") used for explicit refs and scoping.
	Repository string `json:"repository,omitempty"`
	// Checkout is an optional checkout ID when synced from a working copy.
	Checkout string `json:"checkout,omitempty"`
	// Source identifies the producer that synced this target (e.g., "manual", "issues", "symbols").
	Source string `json:"source,omitempty"`
	// Metadata holds optional small key-value display metadata.
	Metadata map[string]string `json:"metadata,omitempty"`
	// UpdatedAt records when the target was last updated in a catalog.
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// Scope restricts eligible targets and configures local tie-breaking.
type Scope struct {
	// Catalogs names the catalogs to query in catalog mode.
	Catalogs []string `json:"catalogs,omitempty"`
	// Connections restricts matches to these connection IDs when non-empty.
	Connections []string `json:"connections,omitempty"`
	// Repositories restricts matches to these repository keys or owner/repo paths when non-empty.
	Repositories []string `json:"repositories,omitempty"`
	// Kinds restricts matches to these node kinds when non-empty.
	Kinds []contextmap.NodeKind `json:"kinds,omitempty"`
	// PrimaryRepository breaks ties in favor of targets belonging to this repository.
	PrimaryRepository string `json:"primaryRepository,omitempty"`
	// PrimaryCheckout breaks ties in favor of targets belonging to this checkout.
	PrimaryCheckout string `json:"primaryCheckout,omitempty"`
}

// Span identifies a text range with UTF-8 byte offsets, 1-based lines, and 0-based UTF-16 columns.
type Span struct {
	ByteStart   int `json:"byteStart"`
	ByteEnd     int `json:"byteEnd"`
	StartLine   int `json:"startLine"`
	StartColumn int `json:"startColumn"`
	EndLine     int `json:"endLine"`
	EndColumn   int `json:"endColumn"`
}

// ResolvedTarget holds the resolved identity, canonical URI, destination, and display metadata.
type ResolvedTarget struct {
	ID          contextmap.NodeID `json:"id"`
	URI         string            `json:"uri"`
	Destination string            `json:"destination"`
	Title       string            `json:"title,omitempty"`
	WebURL      string            `json:"webUrl,omitempty"`
	Connection  string            `json:"connection,omitempty"`
	Forge       string            `json:"forge,omitempty"`
	Repository  string            `json:"repository,omitempty"`
	Checkout    string            `json:"checkout,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Annotation describes one matched span in the input text.
type Annotation struct {
	Span        Span             `json:"span"`
	MatchedText string           `json:"matchedText"`
	DisplayText string           `json:"displayText"`
	Status      AnnotationStatus `json:"status"`
	Explicit    bool             `json:"explicit"`
	InlineCode  bool             `json:"inlineCode,omitempty"`
	RefKind     string           `json:"refKind,omitempty"`
	Target      *ResolvedTarget  `json:"target,omitempty"`
	Candidates  []ResolvedTarget `json:"candidates,omitempty"`
	Excerpt     string           `json:"excerpt,omitempty"`
}

// UnresolvedRef reports an explicit reference (such as [[Missing]] or #9999) that matched no scoped target.
type UnresolvedRef struct {
	Span        Span   `json:"span"`
	MatchedText string `json:"matchedText"`
	RefKind     string `json:"refKind"`
	RawRef      string `json:"rawRef"`
}

// RenderFunc formats a single resolved annotation into replacement text.
type RenderFunc func(Annotation) (string, error)

// Request configures one inline or catalog linking call.
type Request struct {
	// Text is the UTF-8 input text to scan and link.
	Text string `json:"text"`
	// InputMode selects Markdown-aware (default) or plain-text scanning.
	InputMode InputMode `json:"inputMode,omitempty"`
	// WrapInlineCode toggles linking single-token inline code spans in Markdown mode.
	// Nil defaults to true.
	WrapInlineCode *bool `json:"wrapInlineCode,omitempty"`
	// Scope restricts eligible targets and sets tie-breaking preferences.
	Scope Scope `json:"scope"`
	// OccurrencePolicy controls repeated mention linking. Empty defaults to OccurrenceExplicitAllImplicitFirst.
	OccurrencePolicy OccurrencePolicy `json:"occurrencePolicy,omitempty"`
	// OutputFormat controls rendered output syntax. Empty defaults to FormatMarkdown.
	OutputFormat OutputFormat `json:"outputFormat,omitempty"`
	// DestinationMode controls how link destinations are built. Empty defaults to DestinationCanonical.
	DestinationMode DestinationMode `json:"destinationMode,omitempty"`
	// URLTemplates provides per-kind URL templates when DestinationMode is DestinationTemplate.
	URLTemplates map[contextmap.NodeKind]string `json:"urlTemplates,omitempty"`
	// LinkTemplate formats each link when OutputFormat is FormatTemplate.
	LinkTemplate string `json:"linkTemplate,omitempty"`
	// RenderLink overrides built-in link formatting when non-nil (unless FormatAnnotationsOnly).
	RenderLink RenderFunc `json:"-"`
	// Matchers appends custom matchers (such as semantic or LLM matchers) for this request.
	Matchers []Matcher `json:"-"`
	// Source optionally identifies the forge-context node representing this text for write-back.
	Source *contextmap.Node `json:"source,omitempty"`
	// WriteBack requires writing resolved LinkReferences to ContextStore. When false, write-back
	// still runs if both Source and a ContextStore are provided.
	WriteBack bool `json:"writeBack,omitempty"`
	// ContextStore overrides Engine's default forge-context store for write-back.
	ContextStore contextstore.Store `json:"-"`
	// Limits overrides Engine's default resource limits for this request.
	Limits Limits `json:"limits"`
}

// Result holds the rendered output, structured annotations, and unresolved explicit references.
type Result struct {
	// Rendered holds the formatted text, or "" in FormatAnnotationsOnly mode.
	Rendered string `json:"rendered,omitempty"`
	// Annotations holds resolved and ambiguous matches in document order.
	Annotations []Annotation `json:"annotations"`
	// UnresolvedRefs holds explicit references that matched no scoped target.
	UnresolvedRefs []UnresolvedRef `json:"unresolvedRefs,omitempty"`
	// Truncated is true when MaxEmittedLinks stopped emitting additional resolved links.
	Truncated bool `json:"truncated,omitempty"`
}

// TextSegment is a linkable span produced by the scanner.
type TextSegment struct {
	Kind       SegmentKind
	ByteStart  int
	ByteEnd    int
	InnerStart int
	InnerEnd   int
}

// MatchInput carries scanned segments and scoped targets to a Matcher.
type MatchInput struct {
	Text      string
	InputMode InputMode
	Segments  []TextSegment
	Targets   []Target
	Scope     Scope
}

// ScoredCandidate pairs a candidate Target with a matcher-assigned base score.
type ScoredCandidate struct {
	Target Target
	Score  int
}

// MatchProposal is one proposed span match emitted by a Matcher before resolution.
type MatchProposal struct {
	ByteStart   int
	ByteEnd     int
	DisplayText string
	Explicit    bool
	InlineCode  bool
	RefKind     string
	RawRef      string
	Candidates  []ScoredCandidate
}

// Matcher scans text segments against scoped targets and returns candidate match proposals.
// Callers can implement Matcher to add semantic or LLM-based matching alongside built-in matchers.
type Matcher interface {
	Match(ctx context.Context, input MatchInput) ([]MatchProposal, error)
}

// CatalogInfo describes one named target catalog.
type CatalogInfo struct {
	Name      string    `json:"name"`
	Targets   int       `json:"targets"`
	Marker    string    `json:"marker,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// TargetFilter restricts targets loaded from a CatalogStore.
type TargetFilter struct {
	Connections  []string
	Repositories []string
	Kinds        []contextmap.NodeKind
	Source       string
}

// CatalogStore persists named target catalogs for catalog-mode linking.
// Implementations must be safe for concurrent use.
type CatalogStore interface {
	// CreateCatalog creates an empty named catalog or returns ErrExists.
	CreateCatalog(ctx context.Context, name string) error
	// DeleteCatalog removes a named catalog and its targets, or returns ErrNotFound.
	DeleteCatalog(ctx context.Context, name string) error
	// ListCatalogs returns metadata for all catalogs ordered by name.
	ListCatalogs(ctx context.Context) ([]CatalogInfo, error)
	// GetCatalog returns metadata for one catalog or ErrNotFound.
	GetCatalog(ctx context.Context, name string) (CatalogInfo, error)
	// SetCatalogMarker updates the sync marker on an existing catalog.
	SetCatalogMarker(ctx context.Context, name, marker string) error
	// UpsertTargets inserts or replaces targets in catalog within maxTargets capacity.
	UpsertTargets(ctx context.Context, catalog string, targets []Target, maxTargets int) error
	// DeleteTargets removes the specified target IDs from catalog.
	DeleteTargets(ctx context.Context, catalog string, ids []contextmap.NodeID) error
	// ReplaceSourceTargets atomically replaces all targets in catalog with the given source label.
	ReplaceSourceTargets(ctx context.Context, catalog, source string, targets []Target, maxTargets int) error
	// ListTargets returns targets matching filter across the named catalogs, ordered deterministically.
	ListTargets(ctx context.Context, catalogs []string, filter TargetFilter) ([]Target, error)
}
