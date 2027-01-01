# Context map library

`forge-context` models repository locations, typed forge entities, concepts,
and persistent link webs for consumers such as chat, review, and `forge-linker`.

- `github.com/r59q/forge-tools/forge-context/library/contextmap`: zero-import
  core graph, typed `NodeID`, canonical `forge://` URIs, concept discovery,
  focused views, and chat session snapshots.
- `github.com/r59q/forge-tools/forge-context/library/contextstore`: storage
  interface and embedded SQLite backlink store (`modernc.org/sqlite`).

See the [runnable Go example](contextmap/example_test.go) for a review linked
to lines in a file.

## Node identity

`NodeID` is a compact, comparable Go struct usable as a map key. Call
`NodeID.Validate` to validate an ID directly.

| Kind | Required fields | Notes |
| --- | --- | --- |
| `repository` | `Repository` | Stable caller-supplied repository key; root of its hierarchy. |
| `folder`, `file` | `Repository`, `Path` | Clean, case-sensitive `/`-separated relative path (no leading `/`, `.`, `..`, or control chars). |
| `line-range` | `Repository`, `Path`, `Lines` | One-based inclusive `Start <= End`. |
| `concept` | `Concept` | Location-independent key unique among concepts. |
| `branch`, `tag` | `Repository`, `Ref` | Branch or tag name. |
| `issue`, `change` | `Repository`, `Ref` | Positive integer issue or PR/MR number. |
| `commit` | `Repository`, `Ref` | 4–64 character lowercase hex commit SHA. |
| `symbol` | `Repository`, `Path`, `Ref` | Optional `Lines`; symbol defined in `Path`. |
| `pipeline` | `Repository`, `Ref` | Non-empty pipeline ID without whitespace. |
| `evidence` | `Repository`, `Ref` | `<commit>/<name>` evidence entry ID. |

Set unused identity fields to their zero values. A node's optional `Label` is
independent of its identity.

## Canonical `forge://` URIs

`NodeID.URI` encodes any valid `NodeID` deterministically into a canonical
`forge://<kind>/...` URI, and `ParseURI` decodes and validates it back to the
exact `NodeID`:

- `forge://concept/<concept>`
- `forge://repository/<repo>`
- `forge://folder/<repo>/<path>` and `forge://file/<repo>/<path>`
- `forge://line-range/<repo>/<path>#L<start>` (or `#L<start>-L<end>`)
- `forge://branch/<repo>/<ref>`, `forge://tag/<repo>/<ref>`,
  `forge://issue/<repo>/<number>`, `forge://change/<repo>/<number>`,
  `forge://commit/<repo>/<sha>`, `forge://pipeline/<repo>/<id>`
- `forge://symbol/<repo>/<path>[?lines=<start>[-<end>]]#<symbol>`
- `forge://evidence/<repo>/<commit>/<name>`

Repository keys and refs containing `/` or Markdown-significant parentheses are
percent-encoded so every canonical URI round-trips cleanly and stays safe inside
Markdown links.

## Direct relationships and occurrences

Links are directed from `From` to `To`:

- `LinkContains` points from an immediate container to its child (repository →
  root folders/files and repo-scoped entities; folder → child folders/files;
  file → line ranges and symbols).
- `LinkChanges` points from a change node to an affected node.
- `LinkSupportedBy` points from a concept to its evidence.
- `LinkGroups` points from a parent concept to a child concept.
- `LinkReferences` (`"references"`) points from a source node to a mentioned
  node and may carry an optional `Occurrence` (UTF-8 byte offsets, 1-based line
  numbers, 0-based UTF-16 columns, and a bounded excerpt up to
  `MaxExcerptBytes`).

Callers can define additional non-empty link kinds. `NewGraph` accepts explicit
nodes and links, including partial maps. It validates IDs, checks that every
link endpoint exists, and checks containment and occurrence rules. `Nodes` and
`Links` return copies in input order. Use `Node` to resolve either endpoint by
ID.

## Discovering concepts from Markdown titles

Pass a complete snapshot of file IDs and their text to `DiscoverConcepts`.
It returns a fresh graph with every supplied file. In a `.md` file
(case-insensitive), discovery reads the first nonblank line if it starts
with `# ` in column one. Two or more distinct files with the same title
support one concept, regardless of repository or path. The concept key is
`heading:` followed by the lowercased title with whitespace collapsed to
single spaces. The label keeps the spelling from the first supporting file
in repository and path order.

The [billing fixtures](contextmap/testdata) follow refund and statement guides
in the `checkout` and `ledger` repositories. Initially all four guides open
with `# Billing` and support the concept
`NodeID{Kind: KindConcept, Concept: "heading:billing"}`.

| Evidence change | Result |
| --- | --- |
| Retitle the refund guides `# Billing refunds` and the statement guides `# Billing statements`. | Billing splits into two concepts. Each links to its two guides. |
| Add a `# Billing` overview in each repository. | Billing groups both concepts. Its own support links point to the overviews. |
| Remove one overview. | Billing loses its second supporting file and disappears with both grouping links. |
| Restore the four original titles. | The guides and remaining overview now support one Billing concept. |

Grouping uses the longest discovered title that is a whole-word prefix of
the child title. Rebuild from the current files after each edit or deletion.
The same snapshot yields the same ordered nodes and links.

The rule uses literal titles. Generic titles such as “Overview” can group
unrelated files, and synonyms such as “Invoicing” and “Billing” stay separate.
Front matter, alternate heading syntax, and topics mentioned only in body
text fall outside this rule.

## Focused views

Pass any node's `NodeID` to `DirectView` to get the focus, its immediate
neighbors, and the links incident to the focus. `ExpandedView` follows
links repeatedly to return every reachable node and recorded link. Both
return only the focus for an isolated node and report `false` for an absent
focus.

Both views follow incoming and outgoing links and preserve each link's
original direction and kind. From a line, the direct view follows the
file-to-line containment link back to the file. The expanded view also
follows the folder-to-file link back to the folder.

In the expanded result, a link with `link.From == view.Focus` or
`link.To == view.Focus` identifies an immediate neighbor at the other
endpoint. A node reached only through other nodes has no link to the
focus. Each node appears once, identified by its `NodeID`.

## Chat session snapshots

Create a `NewSession(graph)` for each chat, using an existing graph with
labels suitable for display. Pass the file or concept `NodeID` and observed
activity to `Record` as transcript events arrive. A file can be considered,
read, and touched (changed) in the same session. Replaying an observation
preserves the existing record. Mark a concept as included explicitly.

If the agent omits a file or concept, use evidence you already have, such as
a recorded edit or a concept attached by the caller, to supply its graph ID
and activity. Leave out entries for which you have no evidence.

`Snapshot` returns observed nodes and their activities, links between them,
and the direct links and endpoints of included concepts. Endpoints brought in
by a link have activity only if you also observed them. The
[two-turn example](contextmap/session_example_test.go) encodes each snapshot
as JSON and runs without a forge or UI.

```sh
go test -run '^ExampleSession$' -v ./contextmap
```

To explore from a selected node, pass its ID to `Session.DirectView` for its
immediate neighbors or `Session.ExpandedView` for its connected component.
Both return the focus first and preserve link directions. They can reach
unobserved nodes. Only observations recorded in this chat appear as activities.

The [focused chat example](contextmap/session_view_example_test.go) follows
a file the agent read through the discovered Refunds concept to a guide in a
second repository.

## Persistent backlink store (`contextstore`)

Import `github.com/r59q/forge-tools/forge-context/library/contextstore` for
persistent storage backed by embedded SQLite (`modernc.org/sqlite`):

- `OpenSQLite(ctx, filePath)` opens a standalone database file (`0600` mode,
  WAL) or `:memory:`.
- `NewSQLite(ctx, db)` initializes `context_nodes` and `context_links` tables
  on a caller-owned shared `*sql.DB` without taking ownership of `Close`.
- `ReplaceOutgoingLinks` atomically replaces outgoing links for a source node
  (optionally scoped to one `LinkKind`, such as `LinkReferences`) while
  upserting nodes in the same transaction.
- `ForwardLinks` and `Backlinks` return resolved endpoints with mention
  occurrences and excerpts.
- `DirectView` and `ExpandedView` traverse incident links in either direction
  with configurable `MaxDepth`, `MaxNodes`, `MaxLinks`, and `LinkKinds` bounds,
  setting `Truncated` when any bound stops discovery.

## Build and test

Run from this directory with Go 1.27 and golangci-lint v2.15.0.

```sh
gofmt -l .
go mod tidy -diff
CGO_ENABLED=0 go build ./...
go vet ./...
golangci-lint run ./...
go test -race ./...
```
