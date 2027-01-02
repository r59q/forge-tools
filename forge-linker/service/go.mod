module github.com/r59q/forge-tools/forge-linker/service

go 1.27

require (
	github.com/grpc-ecosystem/grpc-gateway/v2 v2.27.3
	github.com/r59q/forge-tools/forge-actions/service v0.0.0
	github.com/r59q/forge-tools/forge-changes/service v0.0.0
	github.com/r59q/forge-tools/forge-checkouts/service v0.0.0
	github.com/r59q/forge-tools/forge-code/service v0.0.0
	github.com/r59q/forge-tools/forge-context/library v0.0.0
	github.com/r59q/forge-tools/forge-core/forgeapi v0.0.0
	github.com/r59q/forge-tools/forge-core/servicekit v0.0.0
	github.com/r59q/forge-tools/forge-evidence/library v0.0.0
	github.com/r59q/forge-tools/forge-issues/service v0.0.0
	github.com/r59q/forge-tools/forge-linker/library v0.0.0
	github.com/r59q/forge-tools/forge-reactor/library v0.0.0
	github.com/r59q/forge-tools/forge-reactor/service v0.0.0
	github.com/r59q/forge-tools/forge-repositories/service v0.0.0
	github.com/r59q/forge-tools/forge-symbols/library v0.0.0
	google.golang.org/genproto/googleapis/api v0.0.0-20250929231259-57b25ae835d4
	google.golang.org/grpc v1.75.1
	google.golang.org/protobuf v1.36.10
)

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v0.1.9 // indirect
	github.com/r59q/forge-tools/forge-actions/library v0.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/tetratelabs/wazero v1.12.0 // indirect
	golang.org/x/exp v0.0.0-20250620022241-b7579e27df2b // indirect
	golang.org/x/net v0.41.0 // indirect
	golang.org/x/sys v0.44.0 // indirect
	golang.org/x/text v0.29.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20250929231259-57b25ae835d4 // indirect
	modernc.org/libc v1.66.10 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
	modernc.org/sqlite v1.39.1 // indirect
)

replace github.com/r59q/forge-tools/forge-actions/library => ../../forge-actions/library

replace github.com/r59q/forge-tools/forge-actions/service => ../../forge-actions/service

replace github.com/r59q/forge-tools/forge-changes/library => ../../forge-changes/library

replace github.com/r59q/forge-tools/forge-changes/service => ../../forge-changes/service

replace github.com/r59q/forge-tools/forge-checkouts/library => ../../forge-checkouts/library

replace github.com/r59q/forge-tools/forge-checkouts/service => ../../forge-checkouts/service

replace github.com/r59q/forge-tools/forge-code/library => ../../forge-code/library

replace github.com/r59q/forge-tools/forge-code/service => ../../forge-code/service

replace github.com/r59q/forge-tools/forge-connector/library => ../../forge-connector/library

replace github.com/r59q/forge-tools/forge-context/library => ../../forge-context/library

replace github.com/r59q/forge-tools/forge-core/forgeapi => ../../forge-core/forgeapi

replace github.com/r59q/forge-tools/forge-core/servicekit => ../../forge-core/servicekit

replace github.com/r59q/forge-tools/forge-evidence/library => ../../forge-evidence/library

replace github.com/r59q/forge-tools/forge-issues/library => ../../forge-issues/library

replace github.com/r59q/forge-tools/forge-issues/service => ../../forge-issues/service

replace github.com/r59q/forge-tools/forge-linker/library => ../library

replace github.com/r59q/forge-tools/forge-reactor/library => ../../forge-reactor/library

replace github.com/r59q/forge-tools/forge-reactor/service => ../../forge-reactor/service

replace github.com/r59q/forge-tools/forge-repositories/library => ../../forge-repositories/library

replace github.com/r59q/forge-tools/forge-repositories/service => ../../forge-repositories/service

replace github.com/r59q/forge-tools/forge-symbols/library => ../../forge-symbols/library
