# Forge Linker

Forge-wide auto-linking and an Obsidian-style link web backed by `forge-context`.
Scans prose and Markdown for forge entities and concepts, returns structured
annotations and rendered text, and records persistent forward links and
backlinks with mention excerpts.

## Layout

- [`library/`](library/README.md): standalone Go linking engine, Markdown/plain
  scanner, explicit & phrase matchers, formatters, pluggable `Matcher`, SQLite
  catalog store, and `forge-context` write-back.
- [`service/`](service/README.md): authenticated gRPC + REST microservice with
  optional adapters across `forge-repositories`, `forge-issues`, `forge-changes`,
  `forge-checkouts`, `forge-symbols`, `forge-context`, `forge-evidence`,
  `forge-code`, `forge-actions`, and `forge-reactor`.
- [`frontend/`](frontend/README.md): framework-agnostic TypeScript package
  (`@r59q/linker`) providing an embeddable linked-text renderer and an
  interactive Obsidian-style link web and backlinks explorer.
