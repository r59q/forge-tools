# Forge-linker library

`forge-linker` scans Markdown and plain text for mentions of forge entities and
concepts, returns structured annotations and formatted linked text, and
optionally writes outgoing `LinkReferences` (with mention excerpts) to
`forge-context`.

- `github.com/r59q/forge-tools/forge-linker/library/linker`: core engine,
  Markdown/plain scanner, explicit and phrase matchers, pluggable `Matcher`
  interface, renderers, destination resolution, and in-memory `MemoryStore`.
- `github.com/r59q/forge-tools/forge-linker/library/sqlite`: embedded SQLite
  `CatalogStore` (`modernc.org/sqlite`), supporting standalone files (`Open`)
  or a shared `*sql.DB` (`New`, compatible with `contextstore.NewSQLite`).

## Two modes, one contract

- **Inline mode (`Engine.LinkInline`):** links text against caller-supplied
  `[]Target` values with no persistence.
- **Catalog mode (`Engine.Link`):** links text against named catalogs stored in
  a `CatalogStore` (`MemoryStore` or `sqlite.Store`).

Both modes share the same matching, resolution, and rendering pipeline and
return identical results for equivalent inputs and target sets.

## Matching and Markdown safety

- **Explicit syntax (`ExplicitMatcher`):** `#42`, `!12`, `owner/repo#42`,
  `owner/repo!12`, `[[Concept]]` / `[[target|label]]` wikilinks,
  `path/file.go:42` / `:10-20` / `#L10-L20`, and short/full commit SHAs.
  On GitHub and Forgejo, `#N` deduplicates PR-vs-issue collisions in favor of
  `change`; on GitLab, `#N` resolves issues and `!N` resolves merge requests.
- **Phrase and alias matching (`PhraseMatcher`):** trie-based longest-match
  with word boundaries. Concepts and explicit aliases match freely in prose;
  bare-prose code symbols stay conservative (unique, case-exact code-shaped
  identifiers), while inline code and wikilinks match symbols freely.
- **Pluggable matchers:** implement `linker.Matcher` and pass it via
  `EngineOptions.Matchers` or `Request.Matchers` to add semantic or LLM
  matchers without changing the output contract.
- **Input modes:** `markdown` (default) skips fenced code blocks, raw URLs,
  HTML tags/anchors/comments, existing Markdown links, and multi-token inline
  code spans, while resolving `[[wikilinks]]` and optionally wrapping
  single-token inline code spans (`WrapInlineCode`, default `true`). `plain`
  scans text without Markdown-specific skipping.

## Scoping, ambiguity, and output

- **Scope & tie-breaking:** filter by `Catalogs`, `Connections`,
  `Repositories`, and `Kinds`, and break local ties with `PrimaryCheckout` and
  `PrimaryRepository`. True ties stay unlinked with ranked `Candidates` in
  `Result.Annotations`; unresolved explicit refs appear in
  `Result.UnresolvedRefs`.
- **Occurrence policy:** `explicit_all_implicit_first` (default), `all`, or
  `first`.
- **Destinations:** `canonical` (`forge://...`, default), `web_url` (with
  canonical fallback), or `template` (per-kind `URLTemplates`).
- **Output formats:** `markdown` (default), `wikilink`, `html` (XSS-escaped),
  `template` (`LinkTemplate`), custom `RenderLink` callback, or
  `annotations_only`.
- **Write-back & bounds:** supply `Request.Source` and a `contextstore.Store`
  to atomically replace outgoing `LinkReferences` with excerpts. `Limits`
  enforces bounds on input size, inline targets, emitted links (`Truncated`),
  excerpt bytes, candidates, and catalog capacity.

## Build and test

Run from this directory with Go 1.27 and golangci-lint v2.15.0:

```sh
gofmt -l .
go mod tidy -diff
CGO_ENABLED=0 go build ./...
go vet ./...
golangci-lint run --config ../../.golangci.yml ./...
go test -race ./...
```
