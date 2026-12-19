module github.com/r59q/forge-tools/forge-flows/library

go 1.27

require (
	github.com/r59q/forge-tools/forge-actions/library v0.0.0
	github.com/r59q/forge-tools/forge-agents/library v0.0.0
	github.com/r59q/forge-tools/forge-changes/library v0.0.0
	github.com/r59q/forge-tools/forge-checkouts/library v0.0.0
	github.com/r59q/forge-tools/forge-code/library v0.0.0
	github.com/r59q/forge-tools/forge-connector/library v0.0.0
	github.com/r59q/forge-tools/forge-core/forgeapi v0.0.0
	github.com/r59q/forge-tools/forge-environments/library v0.0.0
	github.com/r59q/forge-tools/forge-reactor/library v0.0.0
	github.com/r59q/forge-tools/forge-repositories/library v0.0.0
	go.yaml.in/yaml/v3 v3.0.4
)

replace (
	github.com/r59q/forge-tools/forge-actions/library => ../../forge-actions/library
	github.com/r59q/forge-tools/forge-agents/library => ../../forge-agents/library
	github.com/r59q/forge-tools/forge-changes/library => ../../forge-changes/library
	github.com/r59q/forge-tools/forge-checkouts/library => ../../forge-checkouts/library
	github.com/r59q/forge-tools/forge-code/library => ../../forge-code/library
	github.com/r59q/forge-tools/forge-connector/library => ../../forge-connector/library
	github.com/r59q/forge-tools/forge-core/forgeapi => ../../forge-core/forgeapi
	github.com/r59q/forge-tools/forge-environments/library => ../../forge-environments/library
	github.com/r59q/forge-tools/forge-reactor/library => ../../forge-reactor/library
	github.com/r59q/forge-tools/forge-repositories/library => ../../forge-repositories/library
)
