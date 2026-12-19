package createpr_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/createpr"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func ExampleStage_Create() {
	f, cleanup := newFakeForgeRaw(nil, forgeauth.GitHub, "acme/app", "main")
	defer cleanup()
	baseSHA := f.baseCommit()

	extractor := createpr.ExtractorFunc(func(_ context.Context, req createpr.ExtractRequest) (createpr.ExtractedFix, error) {
		return createpr.ExtractedFix{
			Repository: req.Repository,
			BaseCommit: req.BaseCommit,
			HeadCommit: req.HeadCommit,
			Changes: []code.FileChange{{
				Path:    "cmd/app/main.go",
				Mode:    code.ModeFile,
				Content: []byte("package main\n\nfunc main() { println(\"fixed\") }\n"),
			}},
		}, nil
	})

	st, err := createpr.New(createpr.Options{
		Sources:   createpr.StaticSources(f.source("gh-prod", true)),
		Extractor: extractor,
	})
	if err != nil {
		panic(err)
	}

	run, trig := baseRunAndTrigger("gh-prod", "acme/app", "main", baseSHA)
	proposal, err := st.Create(context.Background(), stage.CreatePRRequest{
		Run:    run,
		NodeID: "open-fix-pr",
		Config: blueprint.CreatePRConfig{
			Title:        "fix: resolve deployment failure",
			BranchPrefix: "flow/deploy-fix/",
			Draft:        true,
		},
		Fix: stage.FixResult{
			SandboxID:    "sbx-1",
			Summary:      "Fix deployment entrypoint",
			Branch:       "forge-flows/fix/run-42",
			BaseCommit:   baseSHA,
			HeadCommit:   strings.Repeat("a", 40),
			ChangedFiles: []string{"cmd/app/main.go"},
		},
		Trigger: trig,
	})
	if err != nil {
		panic(err)
	}

	fmt.Printf("%s#%d %s -> %s draft=%t\n",
		proposal.Repository, proposal.Number, proposal.SourceBranch, proposal.TargetBranch, proposal.Draft)
	// Output:
	// acme/app#1 flow/deploy-fix/run-42-open-fix-pr -> main draft=true
}
