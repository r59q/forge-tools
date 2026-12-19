# forge-flows library

Go module: `github.com/r59q/forge-tools/forge-flows/library`.

Defines reusable, credential-free workflow blueprints and the minimal stage
contracts shared between independent stage implementations and a runner. Its
only external dependency is `go.yaml.in/yaml/v3`; it never executes stages or
contacts a forge.

## Packages

| Package     | Use                                                                                 |
| ----------- | ----------------------------------------------------------------------------------- |
| `blueprint` | Acyclic flow graph model, typed input/output ports, YAML/JSON codec and validation. |
| `stage`     | Shared contracts for run identity, trigger context, evidence, sandboxes, fixes and PRs. |

## Blueprints and capabilities

Built-in stage kinds reference capabilities owned by existing forge-tools
without reversing dependencies onto `forge-flows`:

- `trigger` (`forge-reactor.events`, optional `forge-actions.pipeline-logs`)
- `sandbox` (`forge-environments.sandbox`)
- `prompt` (`forge-agents.prompt`)
- `create_pr` (`forge-changes.pull-request`, optional `forge-evidence.entries`)
- `custom` (extensible nodes with explicit typed ports for future stages such as scripts and joins)

Nodes declare distinct named input and output ports, allowing multiple outputs
(for example `logs` and `workspace` evidence) and multiple inputs of the same
kind (for example two `log` inputs on a join node).

See [deployment-failure-fix.yaml](blueprint/testdata/deployment-failure-fix.yaml)
for the credential-free default-branch deployment failure → sandbox → prompt →
PR blueprint fixture.

## Use

```go
bp, err := blueprint.Parse(data)
if err != nil {
	for _, p := range blueprint.ProblemsOf(err) {
		log.Println(p)
	}
	return err
}

order, err := bp.Order() // topological stage order
caps := bp.Capabilities() // existing tool capabilities required
```

Stage implementations implement `stage.TriggerStage`, `stage.SandboxStage`,
`stage.PromptStage` and `stage.CreatePRStage` using `stage.Run`,
`stage.TriggerContext`, `stage.Evidence`, `stage.SandboxRef`, `stage.FixResult`
and `stage.ProposalRef`.

## Build and test

Requires Go 1.27 or newer. From this directory:

```sh
gofmt -l .
go mod tidy -diff
CGO_ENABLED=0 go build ./...
go vet ./...
golangci-lint run --config ../../.golangci.yml ./...
go test -race ./...
```

## License

[MIT](../../LICENSE)
