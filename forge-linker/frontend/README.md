# Forge-linker frontend (`@r59q/linker`)

Framework-agnostic TypeScript package providing an embeddable linked-text
renderer (hover preview cards and click-to-resolve disambiguation popovers) and
an Obsidian-style link web and backlinks explorer for `forge-linker/service`.

## Exports

- **State & model (DOM-free):**
  - `projectAnnotations`, `annotationKey` — maps UTF-16 line/column (or UTF-8 byte) spans onto non-overlapping text segments.
  - `DisambiguationStore` — tracks manual candidate selections, popovers, hover previews, and host resolve callbacks.
  - `createGraphState`, `applyLoadedView`, `computeGraphLayout`, `panViewport`, `zoomViewport`, `toggleKindFilter`, `stepSelectedNode` — pure graph exploration state and bounded radial layout.
  - `LinkerClient`, `LinkerAPIError` — typed REST client for `forge-linker/service`.
  - `createPreviewDataset`, `createFixtureWebDataSource` — synthetic offline fixtures.
- **DOM views:**
  - `mountLinkedText(container, options)` — linked prose with hover preview cards and disambiguation popovers.
  - `mountLinkWeb(container, options)` — interactive SVG neighborhood graph (`Direct` / `Expanded`, pan/zoom, keyboard navigation, kind filters) paired with a synced backlinks panel.
  - `@r59q/linker/styles.css` — themeable stylesheet (`--fl-*` custom properties).

## Development, tests, and preview

Run from this directory with Node >= 24:

```sh
npm ci --ignore-scripts
npm run typecheck
npm run lint
npm run build
npm test
npm run test:browser
```

After `npm run build`, serve `dist/web/` with any static HTTP server to open the
standalone fixture preview without backend services.
