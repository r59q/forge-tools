package blueprint_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
)

func loadFixture(t *testing.T) (*blueprint.Blueprint, []byte) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("testdata", "deployment-failure-fix.yaml"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	bp, err := blueprint.Parse(raw)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	return bp, raw
}

func TestFixtureRoundTripYAMLAndJSON(t *testing.T) {
	bp, raw := loadFixture(t)

	// Verify the shared fixture carries no credentials or live run state.
	lower := strings.ToLower(string(raw))
	for _, forbidden := range []string{"token", "password", "secret", "api_key", "bearer", "run_id", "session_id"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("fixture should not contain %q", forbidden)
		}
	}

	if bp.Version != blueprint.Version {
		t.Fatalf("version = %q, want %q", bp.Version, blueprint.Version)
	}
	if bp.ID != "deploy-failure-autofix" {
		t.Fatalf("id = %q, want deploy-failure-autofix", bp.ID)
	}
	if len(bp.Nodes) != 4 || len(bp.Connections) != 3 {
		t.Fatalf("got %d nodes and %d connections, want 4 and 3", len(bp.Nodes), len(bp.Connections))
	}

	trigger, ok := bp.Node("deploy-failure")
	if !ok || trigger.Trigger == nil {
		t.Fatal("missing deploy-failure trigger node")
	}
	if !trigger.Trigger.Filter.DefaultBranchOnly {
		t.Fatal("expected default_branch_only filter to be true")
	}
	if !reflect.DeepEqual(trigger.Trigger.Filter.Pipelines, []string{"deploy"}) {
		t.Fatalf("pipelines = %v, want [deploy]", trigger.Trigger.Filter.Pipelines)
	}
	if !reflect.DeepEqual(trigger.Trigger.Filter.Results, []string{"failure"}) {
		t.Fatalf("results = %v, want [failure]", trigger.Trigger.Filter.Results)
	}
	if !trigger.Trigger.Collect.PipelineLogs || !trigger.Trigger.Collect.JobsOverview {
		t.Fatal("expected trigger to collect pipeline logs and jobs overview")
	}

	prompt, ok := bp.Node("investigate-and-fix")
	if !ok || prompt.Prompt == nil {
		t.Fatal("missing investigate-and-fix prompt node")
	}
	if !prompt.Prompt.InheritsTriggerContext() || !prompt.Prompt.WaitsForSubagents() {
		t.Fatal("expected prompt to inherit trigger context and wait for sub-agents")
	}

	// Round-trip through YAML.
	yamlOut, err := bp.YAML()
	if err != nil {
		t.Fatalf("encode YAML: %v", err)
	}
	fromYAML, err := blueprint.Parse(yamlOut)
	if err != nil {
		t.Fatalf("re-parse YAML: %v", err)
	}
	if !reflect.DeepEqual(fromYAML, bp) {
		t.Fatalf("YAML round-trip mismatch:\ngot:  %#v\nwant: %#v", fromYAML, bp)
	}

	// Round-trip through JSON.
	jsonOut, err := bp.JSON()
	if err != nil {
		t.Fatalf("encode JSON: %v", err)
	}
	fromJSON, err := blueprint.Parse(jsonOut)
	if err != nil {
		t.Fatalf("re-parse JSON: %v", err)
	}
	if !reflect.DeepEqual(fromJSON, bp) {
		t.Fatalf("JSON round-trip mismatch:\ngot:  %#v\nwant: %#v", fromJSON, bp)
	}

	wantCaps := []blueprint.Capability{
		blueprint.CapabilityPipelineLogs,
		blueprint.CapabilityAgentPrompt,
		blueprint.CapabilityPullRequest,
		blueprint.CapabilitySandbox,
		blueprint.CapabilityEvidence,
		blueprint.CapabilityEvents,
	}
	if got := bp.Capabilities(); !reflect.DeepEqual(got, wantCaps) {
		t.Fatalf("capabilities = %v, want %v", got, wantCaps)
	}
}

func TestMultiOutputAndSameKindMultiInputRoundTrip(t *testing.T) {
	src := `version: v1
id: dual-script-join
name: Dual script logs join
nodes:
  - id: on-push
    kind: trigger
    trigger:
      event: forge.branch.updated
      filter:
        default_branch_only: true
  - id: build-linux
    kind: custom
    custom:
      type: script
      capability: forge-evidence.entries
    inputs:
      - name: trigger
        kind: trigger
        required: true
    outputs:
      - name: logs
        kind: log
      - name: workspace
        kind: evidence
  - id: build-darwin
    kind: custom
    custom:
      type: script
      capability: forge-evidence.entries
    inputs:
      - name: trigger
        kind: trigger
        required: true
    outputs:
      - name: logs
        kind: log
      - name: workspace
        kind: evidence
  - id: combine-logs
    kind: custom
    custom:
      type: join
    inputs:
      - name: linux_log
        kind: log
        required: true
      - name: darwin_log
        kind: log
        required: true
      - name: linux_artifact
        kind: evidence
    outputs:
      - name: combined_log
        kind: log
connections:
  - id: trigger-linux
    from: {node: on-push, port: context}
    to: {node: build-linux, port: trigger}
  - id: trigger-darwin
    from: {node: on-push, port: context}
    to: {node: build-darwin, port: trigger}
  - id: linux-logs-to-join
    from: {node: build-linux, port: logs}
    to: {node: combine-logs, port: linux_log}
  - id: darwin-logs-to-join
    from: {node: build-darwin, port: logs}
    to: {node: combine-logs, port: darwin_log}
  - id: linux-artifact-to-join
    from: {node: build-linux, port: workspace}
    to: {node: combine-logs, port: linux_artifact}
`

	bp, err := blueprint.Parse([]byte(src))
	if err != nil {
		t.Fatalf("parse multi-port blueprint: %v", err)
	}

	joinNode, ok := bp.Node("combine-logs")
	if !ok {
		t.Fatal("missing combine-logs node")
	}
	if len(joinNode.EffectiveInputs()) != 3 {
		t.Fatalf("got %d inputs on combine-logs, want 3", len(joinNode.EffectiveInputs()))
	}

	incoming := bp.Incoming("combine-logs")
	if len(incoming) != 3 {
		t.Fatalf("got %d incoming connections, want 3", len(incoming))
	}
	if incoming[0].To.Port != "linux_log" || incoming[1].To.Port != "darwin_log" || incoming[2].To.Port != "linux_artifact" {
		t.Fatalf("unexpected target ports: %+v", incoming)
	}

	yamlOut, err := bp.YAML()
	if err != nil {
		t.Fatalf("encode YAML: %v", err)
	}
	again, err := blueprint.Parse(yamlOut)
	if err != nil {
		t.Fatalf("re-parse YAML: %v", err)
	}
	if !reflect.DeepEqual(again, bp) {
		t.Fatalf("multi-port round-trip mismatch:\ngot:  %#v\nwant: %#v", again, bp)
	}
}

func TestParseRejectsUnknownFieldsAndEmptyInput(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "empty",
			body: "",
		},
		{
			name: "credential field in trigger",
			body: `version: v1
id: bad-creds
nodes:
  - id: t
    kind: trigger
    token: ghp_secret
    trigger:
      event: forge.pipeline.completed
`,
		},
		{
			name: "live state field on blueprint",
			body: `version: v1
id: bad-state
run_id: run-123
nodes:
  - id: t
    kind: trigger
    trigger:
      event: forge.pipeline.completed
`,
		},
		{
			name: "trailing yaml document",
			body: `version: v1
id: trailing
nodes:
  - id: t
    kind: trigger
    trigger:
      event: forge.pipeline.completed
---
version: v1
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := blueprint.Parse([]byte(tc.body))
			if !errors.Is(err, blueprint.ErrInvalid) {
				t.Fatalf("got error %v, want wrapping ErrInvalid", err)
			}
		})
	}
}
