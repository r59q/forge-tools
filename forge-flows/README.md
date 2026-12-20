# forge-flows

Reusable, credential-free workflow blueprints, a visual blueprint editor and a
runnable Go orchestration library coordinating forge-tools from incoming events
to pull requests.

- [Library](library/): Go module defining the `v1` blueprint model, stage
  contracts, in-memory event-driven scheduler (`runner`), real stage
  implementations (`trigger`, `sandbox`, `prompt`, `createpr`) and the runnable
  `flows` entry point with an offline worked example.
- [Frontend](frontend/): HTML and TypeScript node-and-connection editor that
  authors, validates, imports and exports compatible credential-free `v1` JSON
  blueprints.

## Scope and boundaries

`forge-flows` coordinates stages without taking ownership of other tools'
clients, data or credentials:

- Forge connections and tokens stay in [forge-connector](../forge-connector/).
- Events enter from [forge-reactor](../forge-reactor/) or
  [forge-actions](../forge-actions/) discovery.
- Isolated compute sandboxes and vendor providers stay in
  [forge-environments](../forge-environments/), with staging checkouts in
  [forge-checkouts](../forge-checkouts/).
- Agent sessions, permissions and child delegation stay in
  [forge-agents](../forge-agents/).
- Branch publication and pull requests stay in [forge-code](../forge-code/) and
  [forge-changes](../forge-changes/).

## Quick start (offline)

Run the worked deployment-failure repair flow offline from
[library/](library/):

```sh
cd forge-flows/library
go test -v ./flows -run ExampleRunner
```

See [library/README.md](library/README.md) for wiring real integrations, tool
boundaries and provider limitations, and [frontend/README.md](frontend/README.md)
for the visual blueprint editor.

[MIT](../LICENSE)
