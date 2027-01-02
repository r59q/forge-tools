package linker_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
	"github.com/r59q/forge-tools/forge-context/library/contextstore"
	"github.com/r59q/forge-tools/forge-linker/library/linker"
)

func sampleTargets() []linker.Target {
	const repoKey = "gh/r59q/forge-tools"
	return []linker.Target{
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: repoKey, Ref: "42"},
			Title:      "Forge-linker issue",
			WebURL:     "https://github.com/r59q/forge-tools/issues/42",
			Connection: "github",
			Forge:      "github",
			Repository: "r59q/forge-tools",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindChange, Repository: repoKey, Ref: "99"},
			Title:      "Add linker engine",
			WebURL:     "https://github.com/r59q/forge-tools/pull/99",
			Connection: "github",
			Forge:      "github",
			Repository: "r59q/forge-tools",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindFile, Repository: repoKey, Path: "docs/guide.md"},
			Title:      "Guide",
			WebURL:     "https://github.com/r59q/forge-tools/blob/master/docs/guide.md",
			Connection: "github",
			Forge:      "github",
			Repository: "r59q/forge-tools",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: repoKey, Path: "contextmap/discovery.go", Ref: "DiscoverConcepts"},
			Title:      "DiscoverConcepts",
			Connection: "github",
			Repository: "r59q/forge-tools",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: repoKey, Path: "store.go", Ref: "open"},
			Title:      "open",
			Connection: "github",
			Repository: "r59q/forge-tools",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindCommit, Repository: repoKey, Ref: "bf8732d252c7dcc9f824b13865623c46f8b22d72"},
			Title:      "fix: allow agy account sign-in",
			WebURL:     "https://github.com/r59q/forge-tools/commit/bf8732d252c7dcc9f824b13865623c46f8b22d72",
			Connection: "github",
			Forge:      "github",
			Repository: "r59q/forge-tools",
		},
		{
			ID:      contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "heading:billing"},
			Title:   "Billing",
			Aliases: []string{"invoicing"},
		},
		{
			ID:    contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "heading:billing refunds"},
			Title: "Billing refunds",
		},
	}
}

func TestMarkdownSkippingAndInlineCodeWrapping(t *testing.T) {
	ctx := context.Background()
	eng := linker.NewEngine(linker.EngineOptions{})
	targets := sampleTargets()

	input := strings.Join([]string{
		"See #42, `DiscoverConcepts`, and Billing refunds.",
		"Skip [already #42](https://example.com) and https://example.com/#42.",
		"Skip <a href=\"#\">#42 Billing</a> and <!-- #42 --> and <span data-id=\"#42\">ok</span>.",
		"Skip multi-token `go test #42` and plain word open, but link `open`.",
		"```go",
		"// #42 DiscoverConcepts Billing",
		"```",
		"~~~",
		"#42 Billing",
		"~~~",
	}, "\n")

	res, err := eng.LinkInline(ctx, linker.Request{Text: input}, targets)
	if err != nil {
		t.Fatalf("LinkInline: %v", err)
	}

	if !strings.Contains(res.Rendered, "[#42](forge://issue/gh%2Fr59q%2Fforge-tools/42)") {
		t.Fatalf("expected #42 linked in prose, got:\n%s", res.Rendered)
	}
	if !strings.Contains(res.Rendered, "[`DiscoverConcepts`](forge://symbol/gh%2Fr59q%2Fforge-tools/contextmap/discovery.go#DiscoverConcepts)") {
		t.Fatalf("expected inline code DiscoverConcepts wrapped, got:\n%s", res.Rendered)
	}
	if !strings.Contains(res.Rendered, "[Billing refunds](forge://concept/heading:billing%20refunds)") {
		t.Fatalf("expected longest-match Billing refunds linked, got:\n%s", res.Rendered)
	}
	if !strings.Contains(res.Rendered, "plain word open, but link [`open`](forge://symbol/gh%2Fr59q%2Fforge-tools/store.go#open)") {
		t.Fatalf("expected conservative bare-prose symbol rule + backticked link, got:\n%s", res.Rendered)
	}
	if !strings.Contains(res.Rendered, "[already #42](https://example.com)") ||
		!strings.Contains(res.Rendered, "https://example.com/#42") ||
		!strings.Contains(res.Rendered, "<a href=\"#\">#42 Billing</a>") ||
		!strings.Contains(res.Rendered, "<!-- #42 -->") ||
		!strings.Contains(res.Rendered, "`go test #42`") ||
		!strings.Contains(res.Rendered, "// #42 DiscoverConcepts Billing") ||
		!strings.Contains(res.Rendered, "~~~\n#42 Billing\n~~~") {
		t.Fatalf("protected Markdown regions were modified:\n%s", res.Rendered)
	}

	// Disabling WrapInlineCode leaves single-token backticks untouched.
	noCode, err := eng.LinkInline(ctx, linker.Request{
		Text:           "Call `DiscoverConcepts` and DiscoverConcepts.",
		WrapInlineCode: linker.BoolPtr(false),
	}, targets)
	if err != nil {
		t.Fatalf("LinkInline no inline code: %v", err)
	}
	if !strings.HasPrefix(noCode.Rendered, "Call `DiscoverConcepts` and [DiscoverConcepts](") {
		t.Fatalf("unexpected WrapInlineCode=false result: %s", noCode.Rendered)
	}

	// Plain mode links text inside backticks and brackets without Markdown skipping.
	plain, err := eng.LinkInline(ctx, linker.Request{
		Text:      "``` #42 ```",
		InputMode: linker.InputPlain,
	}, targets)
	if err != nil {
		t.Fatalf("LinkInline plain mode: %v", err)
	}
	if !strings.Contains(plain.Rendered, "[#42](forge://issue/gh%2Fr59q%2Fforge-tools/42)") {
		t.Fatalf("expected plain mode to link #42, got: %s", plain.Rendered)
	}
}

func TestExplicitRefsWikilinksAndPRDeduplication(t *testing.T) {
	ctx := context.Background()
	eng := linker.NewEngine(linker.EngineOptions{})

	targets := append(sampleTargets(),
		// Same GitHub repo has BOTH issue #99 and PR #99: #99 must deduplicate to change!
		linker.Target{
			ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/r59q/forge-tools", Ref: "99"},
			Title:      "PR 99 mirrored as issue",
			Connection: "github",
			Forge:      "github",
			Repository: "r59q/forge-tools",
		},
		// GitLab repo has separate issue #12 and MR !12.
		linker.Target{
			ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gl/acme/core", Ref: "12"},
			Title:      "GitLab issue 12",
			Connection: "gitlab",
			Forge:      "gitlab",
			Repository: "acme/core",
		},
		linker.Target{
			ID:         contextmap.NodeID{Kind: contextmap.KindChange, Repository: "gl/acme/core", Ref: "12"},
			Title:      "GitLab MR 12",
			Connection: "gitlab",
			Forge:      "gitlab",
			Repository: "acme/core",
		},
	)

	text := "PR #99, GitLab #12 vs !12, cross r59q/forge-tools#42, [[Billing|Billing Guide]], docs/guide.md:10-20, docs/guide.md#L5, bf8732d, [[Missing]], #9999."
	res, err := eng.LinkInline(ctx, linker.Request{Text: text}, targets)
	if err != nil {
		t.Fatalf("LinkInline: %v", err)
	}

	checks := []string{
		"[#99](forge://change/gh%2Fr59q%2Fforge-tools/99)",
		"[#12](forge://issue/gl%2Facme%2Fcore/12)",
		"[!12](forge://change/gl%2Facme%2Fcore/12)",
		"[r59q/forge-tools#42](forge://issue/gh%2Fr59q%2Fforge-tools/42)",
		"[Billing Guide](forge://concept/heading:billing)",
		"[docs/guide.md:10-20](forge://line-range/gh%2Fr59q%2Fforge-tools/docs/guide.md#L10-L20)",
		"[docs/guide.md#L5](forge://line-range/gh%2Fr59q%2Fforge-tools/docs/guide.md#L5)",
		"[bf8732d](forge://commit/gh%2Fr59q%2Fforge-tools/bf8732d252c7dcc9f824b13865623c46f8b22d72)",
		"[[Missing]]",
		"#9999",
	}
	for _, want := range checks {
		if !strings.Contains(res.Rendered, want) {
			t.Errorf("rendered missing %q:\n%s", want, res.Rendered)
		}
	}
	if len(res.UnresolvedRefs) != 2 {
		t.Fatalf("UnresolvedRefs = %+v, want 2 ([[Missing]] and #9999)", res.UnresolvedRefs)
	}
	if res.UnresolvedRefs[0].RawRef != "Missing" || res.UnresolvedRefs[1].RawRef != "#9999" {
		t.Fatalf("unexpected UnresolvedRefs: %+v", res.UnresolvedRefs)
	}
}

func TestScopingTieBreakingAndAmbiguityPreservation(t *testing.T) {
	ctx := context.Background()
	eng := linker.NewEngine(linker.EngineOptions{})

	targets := []linker.Target{
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/acme/alpha", Ref: "7"},
			Title:      "Alpha #7",
			Connection: "gh",
			Forge:      "github",
			Repository: "acme/alpha",
			Checkout:   "chk-alpha",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/acme/beta", Ref: "7"},
			Title:      "Beta #7",
			Connection: "gh",
			Forge:      "github",
			Repository: "acme/beta",
			Checkout:   "chk-beta",
		},
	}

	// Without a primary repo/checkout, #7 is a true tie: stays unlinked with 2 ranked candidates.
	amb, err := eng.LinkInline(ctx, linker.Request{Text: "Fix #7 now."}, targets)
	if err != nil {
		t.Fatalf("LinkInline ambiguous: %v", err)
	}
	if amb.Rendered != "Fix #7 now." {
		t.Fatalf("ambiguous match should stay unlinked, got %q", amb.Rendered)
	}
	if len(amb.Annotations) != 1 || amb.Annotations[0].Status != linker.StatusAmbiguous || len(amb.Annotations[0].Candidates) != 2 {
		t.Fatalf("unexpected ambiguous annotations: %+v", amb.Annotations)
	}

	// PrimaryRepository breaks the tie in favor of beta.
	broken, err := eng.LinkInline(ctx, linker.Request{
		Text:  "Fix #7 now.",
		Scope: linker.Scope{PrimaryRepository: "acme/beta"},
	}, targets)
	if err != nil {
		t.Fatalf("LinkInline primary repo: %v", err)
	}
	if !strings.Contains(broken.Rendered, "[#7](forge://issue/gh%2Facme%2Fbeta/7)") {
		t.Fatalf("expected PrimaryRepository tie-break to beta, got %q", broken.Rendered)
	}

	// PrimaryCheckout outranks PrimaryRepository.
	chkBroken, err := eng.LinkInline(ctx, linker.Request{
		Text: "Fix #7 now.",
		Scope: linker.Scope{
			PrimaryRepository: "acme/beta",
			PrimaryCheckout:   "chk-alpha",
		},
	}, targets)
	if err != nil {
		t.Fatalf("LinkInline primary checkout: %v", err)
	}
	if !strings.Contains(chkBroken.Rendered, "[#7](forge://issue/gh%2Facme%2Falpha/7)") {
		t.Fatalf("expected PrimaryCheckout tie-break to alpha, got %q", chkBroken.Rendered)
	}

	// Explicit Scope.Repositories filters out beta completely.
	filtered, err := eng.LinkInline(ctx, linker.Request{
		Text:  "Fix #7 now.",
		Scope: linker.Scope{Repositories: []string{"acme/alpha"}},
	}, targets)
	if err != nil {
		t.Fatalf("LinkInline scoped: %v", err)
	}
	if !strings.Contains(filtered.Rendered, "[#7](forge://issue/gh%2Facme%2Falpha/7)") {
		t.Fatalf("expected scoped filter to alpha, got %q", filtered.Rendered)
	}
}

func TestOccurrencePolicies(t *testing.T) {
	ctx := context.Background()
	eng := linker.NewEngine(linker.EngineOptions{})
	targets := sampleTargets()
	text := "#42 then #42; Billing then invoicing."

	// Default: explicit_all_implicit_first links both #42s and only the first concept mention.
	defRes, err := eng.LinkInline(ctx, linker.Request{Text: text}, targets)
	if err != nil {
		t.Fatalf("default policy: %v", err)
	}
	if len(defRes.Annotations) != 3 {
		t.Fatalf("default policy annotations = %d, want 3: %+v", len(defRes.Annotations), defRes.Annotations)
	}

	// OccurrenceAll links every mention (4 total).
	allRes, err := eng.LinkInline(ctx, linker.Request{
		Text:             text,
		OccurrencePolicy: linker.OccurrenceAll,
	}, targets)
	if err != nil {
		t.Fatalf("all policy: %v", err)
	}
	if len(allRes.Annotations) != 4 {
		t.Fatalf("all policy annotations = %d, want 4", len(allRes.Annotations))
	}

	// OccurrenceFirst links only the first occurrence of each target (2 total).
	firstRes, err := eng.LinkInline(ctx, linker.Request{
		Text:             text,
		OccurrencePolicy: linker.OccurrenceFirst,
	}, targets)
	if err != nil {
		t.Fatalf("first policy: %v", err)
	}
	if len(firstRes.Annotations) != 2 {
		t.Fatalf("first policy annotations = %d, want 2", len(firstRes.Annotations))
	}
}

func TestOutputFormatsAndDestinationModes(t *testing.T) {
	ctx := context.Background()
	eng := linker.NewEngine(linker.EngineOptions{})
	targets := sampleTargets()
	text := "See #42, `DiscoverConcepts`, and <script>Billing</script>."

	// Wikilink + web_url (with canonical fallback for symbol without WebURL).
	wiki, err := eng.LinkInline(ctx, linker.Request{
		Text:            "See #42 and `DiscoverConcepts`.",
		OutputFormat:    linker.FormatWikilink,
		DestinationMode: linker.DestinationWebURL,
	}, targets)
	if err != nil {
		t.Fatalf("wikilink web_url: %v", err)
	}
	wantWiki := "See [[https://github.com/r59q/forge-tools/issues/42|#42]] and " +
		"[[forge://symbol/gh%2Fr59q%2Fforge-tools/contextmap/discovery.go#DiscoverConcepts|`DiscoverConcepts`]]."
	if wiki.Rendered != wantWiki {
		t.Fatalf("wikilink rendered:\n got: %s\nwant: %s", wiki.Rendered, wantWiki)
	}

	// HTML format escapes untrusted text and renders inline code inside <code>.
	htmlRes, err := eng.LinkInline(ctx, linker.Request{
		Text:         text,
		InputMode:    linker.InputPlain,
		OutputFormat: linker.FormatHTML,
	}, targets)
	if err != nil {
		t.Fatalf("html format: %v", err)
	}
	if strings.Contains(htmlRes.Rendered, "<script>") || !strings.Contains(htmlRes.Rendered, "&lt;script&gt;") {
		t.Fatalf("HTML output did not escape script tag: %s", htmlRes.Rendered)
	}
	if !strings.Contains(htmlRes.Rendered, `data-forge-kind="issue"`) {
		t.Fatalf("HTML output missing data attributes: %s", htmlRes.Rendered)
	}

	// DestinationTemplate + FormatTemplate.
	tmplRes, err := eng.LinkInline(ctx, linker.Request{
		Text:            "Check #42 and Billing.",
		OutputFormat:    linker.FormatTemplate,
		LinkTemplate:    "<{kind}:{text}=>{destination}>",
		DestinationMode: linker.DestinationTemplate,
		URLTemplates: map[contextmap.NodeKind]string{
			contextmap.KindIssue: "https://app.example/{repository}/issues/{ref}",
		},
	}, targets)
	if err != nil {
		t.Fatalf("template format: %v", err)
	}
	wantTmpl := "Check <issue:#42=>https://app.example/r59q/forge-tools/issues/42> and <concept:Billing=>forge://concept/heading:billing>."
	if tmplRes.Rendered != wantTmpl {
		t.Fatalf("template rendered = %q, want %q", tmplRes.Rendered, wantTmpl)
	}

	// Custom RenderLink callback.
	cbRes, err := eng.LinkInline(ctx, linker.Request{
		Text: "Check #42.",
		RenderLink: func(ann linker.Annotation) (string, error) {
			return "CUSTOM(" + ann.Target.ID.Ref + ")", nil
		},
	}, targets)
	if err != nil || cbRes.Rendered != "Check CUSTOM(42)." {
		t.Fatalf("RenderLink = (%q, %v), want %q", cbRes.Rendered, err, "Check CUSTOM(42).")
	}

	// AnnotationsOnly omits rendered text.
	annOnly, err := eng.LinkInline(ctx, linker.Request{
		Text:         "Check #42.",
		OutputFormat: linker.FormatAnnotationsOnly,
	}, targets)
	if err != nil || annOnly.Rendered != "" || len(annOnly.Annotations) != 1 {
		t.Fatalf("annotations_only = (%q, %d, %v)", annOnly.Rendered, len(annOnly.Annotations), err)
	}
}

func TestUTF16ColumnsCustomMatcherWriteBackAndLimits(t *testing.T) {
	ctx := context.Background()
	ctxStore, err := contextstore.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = ctxStore.Close() }()

	customTarget := linker.Target{
		ID:    contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "semantic:auth"},
		Title: "Authentication",
	}
	customMatcher := funcMatcher(func(_ context.Context, in linker.MatchInput) ([]linker.MatchProposal, error) {
		idx := strings.Index(in.Text, "login flow")
		if idx < 0 {
			return nil, nil
		}
		return []linker.MatchProposal{{
			ByteStart:   idx,
			ByteEnd:     idx + len("login flow"),
			DisplayText: "login flow",
			RefKind:     "semantic",
			Candidates:  []linker.ScoredCandidate{{Target: customTarget, Score: 80}},
		}}, nil
	})

	eng := linker.NewEngine(linker.EngineOptions{
		ContextStore: ctxStore,
		Matchers:     []linker.Matcher{customMatcher},
	})

	source := contextmap.Node{
		ID:    contextmap.NodeID{Kind: contextmap.KindFile, Repository: "gh/r59q/forge-tools", Path: "notes.md"},
		Label: "Notes",
	}
	// Emoji 🚀 is 4 UTF-8 bytes and 2 UTF-16 code units.
	text := "Line 1\n🚀 #42 mentions login flow."
	targets := append(sampleTargets(), customTarget)

	res, err := eng.LinkInline(ctx, linker.Request{
		Text:      text,
		Source:    &source,
		WriteBack: true,
	}, targets)
	if err != nil {
		t.Fatalf("LinkInline with write-back: %v", err)
	}
	if len(res.Annotations) != 2 {
		t.Fatalf("expected 2 annotations (explicit #42 + semantic login flow), got %+v", res.Annotations)
	}
	// On line 2: "🚀 " is 2 + 1 = 3 UTF-16 units, "#42" ends at 6.
	sp := res.Annotations[0].Span
	if sp.StartLine != 2 || sp.StartColumn != 3 || sp.EndLine != 2 || sp.EndColumn != 6 {
		t.Fatalf("UTF-16 span = %+v, want line 2 cols [3,6)", sp)
	}

	// Verify backlinks persisted in contextstore with excerpts.
	issueID := contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "gh/r59q/forge-tools", Ref: "42"}
	backlinks, err := ctxStore.Backlinks(ctx, issueID, contextstore.LinkQuery{})
	if err != nil || len(backlinks) != 1 || backlinks[0].From.ID != source.ID || backlinks[0].Link.Occurrence.Excerpt == "" {
		t.Fatalf("unexpected persisted backlinks: %+v (err=%v)", backlinks, err)
	}

	// Re-linking without #42 atomically clears the stale backlink.
	if _, err := eng.LinkInline(ctx, linker.Request{Text: "Just login flow.", Source: &source, WriteBack: true}, targets); err != nil {
		t.Fatalf("second LinkInline write-back: %v", err)
	}
	cleared, err := ctxStore.Backlinks(ctx, issueID, contextstore.LinkQuery{})
	if err != nil || len(cleared) != 0 {
		t.Fatalf("stale backlink remained after re-link: %+v (err=%v)", cleared, err)
	}

	// Limits: MaxInputBytes, MaxInlineTargets, MaxEmittedLinks + Truncated, WriteBack missing source.
	if _, err := eng.LinkInline(ctx, linker.Request{Text: "123456", Limits: linker.Limits{MaxInputBytes: 5}}, nil); !errors.Is(err, linker.ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge on input bytes, got %v", err)
	}
	if _, err := eng.LinkInline(ctx, linker.Request{Text: "ok", Limits: linker.Limits{MaxInlineTargets: 1}}, targets); !errors.Is(err, linker.ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge on inline targets, got %v", err)
	}
	trunc, err := eng.LinkInline(ctx, linker.Request{
		Text:   "#42 and #99 and Billing.",
		Limits: linker.Limits{MaxEmittedLinks: 1, MaxExcerptBytes: 12},
	}, targets)
	if err != nil || !trunc.Truncated || len(trunc.Annotations) != 1 || len(trunc.Annotations[0].Excerpt) > 12 {
		t.Fatalf("truncation/excerpt check failed: %+v (err=%v)", trunc, err)
	}
	if _, err := eng.LinkInline(ctx, linker.Request{Text: "ok", WriteBack: true}, nil); !errors.Is(err, linker.ErrInvalid) {
		t.Fatalf("expected ErrInvalid when WriteBack=true without Source, got %v", err)
	}
}

type funcMatcher func(context.Context, linker.MatchInput) ([]linker.MatchProposal, error)

func (f funcMatcher) Match(ctx context.Context, input linker.MatchInput) ([]linker.MatchProposal, error) {
	return f(ctx, input)
}

func TestForgejoPRDedupeWordBoundariesDuplicateSymbolsAndUnresolvedCommits(t *testing.T) {
	ctx := context.Background()
	ctxStore, err := contextstore.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = ctxStore.Close() }()

	eng := linker.NewEngine(linker.EngineOptions{ContextStore: ctxStore})
	targets := []linker.Target{
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindIssue, Repository: "fj/org/repo", Ref: "15"},
			Title:      "Forgejo PR 15 as issue",
			Forge:      "forgejo",
			Repository: "org/repo",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindChange, Repository: "fj/org/repo", Ref: "15"},
			Title:      "Forgejo PR 15",
			Forge:      "forgejo",
			Repository: "org/repo",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: "fj/org/repo", Path: "a.go", Ref: "Run"},
			Title:      "Run (a)",
			Repository: "org/repo",
		},
		{
			ID:         contextmap.NodeID{Kind: contextmap.KindSymbol, Repository: "fj/org/other", Path: "b.go", Ref: "Run"},
			Title:      "Run (b)",
			Repository: "org/other",
		},
		{
			ID:    contextmap.NodeID{Kind: contextmap.KindConcept, Concept: "heading:billing"},
			Title: "Billing",
		},
	}

	// Verify:
	// - Forgejo #15 deduplicates to KindChange.
	// - Rebilling and BillingSystem do NOT match Billing (word boundaries).
	// - Duplicate symbol Run does NOT match in bare prose, but IS ambiguous inside `Run`.
	// - Canonical [[forge://...]] wikilink resolves directly.
	// - Unresolved !8888, missing/file.go:10, and commit SHAs are reported, while UUIDs and plain numbers are NOT.
	text := "Forgejo #15, Rebilling, BillingSystem, bare Run, backtick `Run`, " +
		"[[forge://concept/heading:billing|Canon]], !8888, missing/file.go:10, " +
		"a1b2c3d, 0123456789abcdef0123456789abcdef01234567, 8a608677-95f9-41f6-aa6c-bfda81d8ae7f, 1234567."

	source := contextmap.Node{
		ID:    contextmap.NodeID{Kind: contextmap.KindFile, Repository: "fj/org/repo", Path: "CHANGELOG.md"},
		Label: "Changelog",
	}
	res, err := eng.LinkInline(ctx, linker.Request{Text: text, Source: &source, WriteBack: true}, targets)
	if err != nil {
		t.Fatalf("LinkInline: %v", err)
	}

	if !strings.Contains(res.Rendered, "[#15](forge://change/fj%2Forg%2Frepo/15)") {
		t.Fatalf("expected Forgejo #15 deduplicated to change, got:\n%s", res.Rendered)
	}
	if !strings.Contains(res.Rendered, "Rebilling, BillingSystem, bare Run, backtick `Run`") {
		t.Fatalf("word boundaries or duplicate symbol conservatism violated:\n%s", res.Rendered)
	}
	if !strings.Contains(res.Rendered, "[Canon](forge://concept/heading:billing)") {
		t.Fatalf("expected canonical forge:// wikilink resolved, got:\n%s", res.Rendered)
	}

	// Check ambiguous `Run` annotation.
	ambiguousFound := false
	for _, ann := range res.Annotations {
		if ann.MatchedText == "`Run`" && ann.Status == linker.StatusAmbiguous && len(ann.Candidates) == 2 {
			ambiguousFound = true
		}
	}
	if !ambiguousFound {
		t.Fatalf("expected ambiguous annotation for `Run`, got %+v", res.Annotations)
	}

	// Exactly 4 unresolved refs: !8888, missing/file.go:10, a1b2c3d, and 40-char SHA (NOT UUID or 1234567).
	if len(res.UnresolvedRefs) != 4 {
		t.Fatalf("UnresolvedRefs = %+v, want 4", res.UnresolvedRefs)
	}

	// Verify DirectView and ExpandedView on contextstore reflect written references.
	view, found, err := ctxStore.DirectView(ctx, source.ID, contextstore.ViewOptions{})
	if err != nil || !found || len(view.Nodes) != 3 || len(view.Links) != 2 {
		t.Fatalf("DirectView after write-back = (%+v, %t, %v), want 3 nodes and 2 links", view, found, err)
	}

	// Invalid UTF-8 and NUL bytes must return ErrInvalid.
	if _, err := eng.LinkInline(ctx, linker.Request{Text: "bad\x00input"}, targets); !errors.Is(err, linker.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on NUL byte, got %v", err)
	}
	if _, err := eng.LinkInline(ctx, linker.Request{Text: string([]byte{0xff, 0xfe})}, targets); !errors.Is(err, linker.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on invalid UTF-8, got %v", err)
	}

	// Explicit pipeline refs resolve pipelines and report missing runs in UnresolvedRefs.
	pipeTarget := linker.Target{
		ID:         contextmap.NodeID{Kind: contextmap.KindPipeline, Repository: "fj/org/repo", Ref: "555"},
		Title:      "CI build",
		WebURL:     "https://codeberg.org/org/repo/actions/runs/555",
		Repository: "org/repo",
	}
	pipeRes, err := eng.LinkInline(ctx, linker.Request{
		Text:            "Check pipeline #555, `pipeline:555`, and run #777.",
		DestinationMode: linker.DestinationWebURL,
	}, []linker.Target{pipeTarget})
	if err != nil {
		t.Fatalf("pipeline LinkInline: %v", err)
	}
	if !strings.Contains(pipeRes.Rendered, "[pipeline #555](https://codeberg.org/org/repo/actions/runs/555)") ||
		!strings.Contains(pipeRes.Rendered, "[`pipeline:555`](https://codeberg.org/org/repo/actions/runs/555)") {
		t.Fatalf("unexpected pipeline rendered output: %s", pipeRes.Rendered)
	}
	if len(pipeRes.UnresolvedRefs) != 1 || pipeRes.UnresolvedRefs[0].RefKind != "pipeline" || pipeRes.UnresolvedRefs[0].RawRef != "777" {
		t.Fatalf("unexpected pipeline unresolved refs: %+v", pipeRes.UnresolvedRefs)
	}
}
