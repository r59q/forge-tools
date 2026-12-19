# forge-flows frontend

Visual node and connection workflow editor for `forge-flows`, built with plain
HTML, CSS, and TypeScript.

Authors can add, arrange, connect, disconnect, and remove workflow stages on a
shader-graph style canvas, edit stage settings in the inspector, and inspect or
replace the in-memory graph for future import/export integrations.

## Structure

- `src/model/`: framework-independent workflow graph types, canonical stage
  definitions, local examples, and `FlowGraphStore` (`getGraph`,
  `replaceGraph`, mutations, and selection state).
- `src/view/`: DOM canvas, SVG Bezier connection layer, toolbar, and inspector
  forms.
- `src/editor.ts`: `FlowEditor` and `mountFlowEditor` controller.
- `app/`: standalone demo host mounting the editor with built-in examples.

## Built-in stages and examples

- Built-in stages: `trigger`, `sandbox`, `prompt`, `create_pr`, plus extensible
  `custom` nodes with explicit named ports.
- Local examples:
  - **Deployment failure autofix**: four-stage default-branch deployment failure
    -> sandbox -> prompt -> create PR flow.
  - **Multi-port diagnostics**: demonstrates multiple named outputs and multiple
    inputs of the same kind (`deploy_logs`, `test_logs`, `workspace`).
  - **Empty canvas**: start from scratch.

## Programmatic graph access

```ts
import { mountFlowEditor } from "@r59q/flows";

const editor = mountFlowEditor(document.getElementById("app")!);
const snapshot = editor.getGraph();
editor.replaceGraph(snapshot);
```

## Build, lint, and test

Requires Node 24 or newer. From `forge-flows/frontend/`:

```sh
npm ci --ignore-scripts
npm run typecheck
npm run lint
npm test
npm run build
npx playwright install --with-deps chromium
npm run test:browser
```

To try the standalone demo locally after building, serve `dist/web/` with any
static file server (for example `python3 -m http.server -d dist/web 8080`).

## License

[MIT](../../LICENSE)
