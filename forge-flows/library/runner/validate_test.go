package runner_test

import (
	"context"
	"errors"
	"testing"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
	"github.com/r59q/forge-tools/forge-flows/library/runner"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

func TestInvalidAndUnsupportedGraphsFailWithoutSideEffects(t *testing.T) {
	customScriptJoinYAML := `version: v1
id: dual-script-join
nodes:
  - id: on-push
    kind: trigger
    trigger:
      event: forge.branch.updated
  - id: build-linux
    kind: custom
    custom:
      type: script
    inputs:
      - name: trigger
        kind: trigger
        required: true
    outputs:
      - name: logs
        kind: log
  - id: build-darwin
    kind: custom
    custom:
      type: script
    inputs:
      - name: trigger
        kind: trigger
        required: true
    outputs:
      - name: logs
        kind: log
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
    outputs:
      - name: combined
        kind: log
connections:
  - from: {node: on-push, port: context}
    to: {node: build-linux, port: trigger}
  - from: {node: on-push, port: context}
    to: {node: build-darwin, port: trigger}
  - from: {node: build-linux, port: logs}
    to: {node: combine-logs, port: linux_log}
  - from: {node: build-darwin, port: logs}
    to: {node: combine-logs, port: darwin_log}
`
	customScriptJoinBP, err := blueprint.Parse([]byte(customScriptJoinYAML))
	if err != nil {
		t.Fatalf("parse dual-script-join: %v", err)
	}

	extraInputPromptBP := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "extra-input-prompt",
		Nodes: []blueprint.Node{
			{ID: "t", Kind: blueprint.KindTrigger, Trigger: &blueprint.TriggerConfig{Event: "forge.pipeline.completed"}},
			{ID: "s", Kind: blueprint.KindSandbox, Sandbox: &blueprint.SandboxConfig{Image: "img:1"}},
			{
				ID:     "p",
				Kind:   blueprint.KindPrompt,
				Prompt: &blueprint.PromptConfig{Prompt: "fix"},
				Inputs: []blueprint.Port{
					{Name: blueprint.PortSandbox, Kind: blueprint.PortKindSandbox, Required: true},
					{Name: "diagnostics", Kind: blueprint.PortKindEvidence},
				},
			},
		},
		Connections: []blueprint.Connection{
			{From: blueprint.Endpoint{Node: "t", Port: blueprint.PortContext}, To: blueprint.Endpoint{Node: "s", Port: blueprint.PortTrigger}},
			{From: blueprint.Endpoint{Node: "s", Port: blueprint.PortSandbox}, To: blueprint.Endpoint{Node: "p", Port: blueprint.PortSandbox}},
		},
	}

	extraOutputSandboxBP := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "extra-output-sandbox",
		Nodes: []blueprint.Node{
			{ID: "t", Kind: blueprint.KindTrigger, Trigger: &blueprint.TriggerConfig{Event: "forge.pipeline.completed"}},
			{
				ID:      "s",
				Kind:    blueprint.KindSandbox,
				Sandbox: &blueprint.SandboxConfig{Image: "img:1"},
				Outputs: []blueprint.Port{
					{Name: blueprint.PortSandbox, Kind: blueprint.PortKindSandbox},
					{Name: "logs", Kind: blueprint.PortKindLog},
				},
			},
		},
		Connections: []blueprint.Connection{
			{From: blueprint.Endpoint{Node: "t", Port: blueprint.PortContext}, To: blueprint.Endpoint{Node: "s", Port: blueprint.PortTrigger}},
		},
	}

	multiTriggerBP := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "multi-trigger",
		Nodes: []blueprint.Node{
			{ID: "t1", Kind: blueprint.KindTrigger, Trigger: &blueprint.TriggerConfig{Event: "forge.pipeline.completed"}},
			{ID: "t2", Kind: blueprint.KindTrigger, Trigger: &blueprint.TriggerConfig{Event: "forge.branch.updated"}},
			{ID: "s1", Kind: blueprint.KindSandbox, Sandbox: &blueprint.SandboxConfig{Image: "img:1"}},
		},
		Connections: []blueprint.Connection{
			{From: blueprint.Endpoint{Node: "t1", Port: blueprint.PortContext}, To: blueprint.Endpoint{Node: "s1", Port: blueprint.PortTrigger}},
		},
	}

	cycleBP := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "cycle",
		Nodes: []blueprint.Node{
			{
				ID:      "a",
				Kind:    blueprint.KindCustom,
				Custom:  &blueprint.CustomConfig{Type: "script"},
				Inputs:  []blueprint.Port{{Name: "in", Kind: blueprint.PortKindLog}},
				Outputs: []blueprint.Port{{Name: "out", Kind: blueprint.PortKindLog}},
			},
			{
				ID:      "b",
				Kind:    blueprint.KindCustom,
				Custom:  &blueprint.CustomConfig{Type: "script"},
				Inputs:  []blueprint.Port{{Name: "in", Kind: blueprint.PortKindLog}},
				Outputs: []blueprint.Port{{Name: "out", Kind: blueprint.PortKindLog}},
			},
		},
		Connections: []blueprint.Connection{
			{From: blueprint.Endpoint{Node: "a", Port: "out"}, To: blueprint.Endpoint{Node: "b", Port: "in"}},
			{From: blueprint.Endpoint{Node: "b", Port: "out"}, To: blueprint.Endpoint{Node: "a", Port: "in"}},
		},
	}

	missingRequiredInputBP := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "missing-input",
		Nodes: []blueprint.Node{
			{ID: "t", Kind: blueprint.KindTrigger, Trigger: &blueprint.TriggerConfig{Event: "forge.pipeline.completed"}},
			{ID: "s", Kind: blueprint.KindSandbox, Sandbox: &blueprint.SandboxConfig{Image: "img:1"}},
		},
	}

	badRepoGlobBP := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "bad-repo-glob",
		Nodes: []blueprint.Node{
			{
				ID:   "t",
				Kind: blueprint.KindTrigger,
				Trigger: &blueprint.TriggerConfig{
					Event:  "forge.pipeline.completed",
					Filter: blueprint.EventFilter{Repositories: []string{"acme/[unclosed"}},
				},
			},
		},
	}

	badBranchGlobBP := &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "bad-branch-glob",
		Nodes: []blueprint.Node{
			{
				ID:   "t",
				Kind: blueprint.KindTrigger,
				Trigger: &blueprint.TriggerConfig{
					Event:  "forge.pipeline.completed",
					Filter: blueprint.EventFilter{Branches: []string{"release/[unclosed"}},
				},
			},
		},
	}

	cases := []struct {
		name    string
		bp      *blueprint.Blueprint
		wantErr error
	}{
		{name: "nil blueprint", bp: nil, wantErr: blueprint.ErrInvalid},
		{name: "cycle blueprint", bp: cycleBP, wantErr: blueprint.ErrInvalid},
		{name: "missing required input", bp: missingRequiredInputBP, wantErr: blueprint.ErrInvalid},
		{name: "bad repository glob", bp: badRepoGlobBP, wantErr: runner.ErrInvalid},
		{name: "bad branch glob", bp: badBranchGlobBP, wantErr: runner.ErrInvalid},
		{name: "custom script and join graph", bp: customScriptJoinBP, wantErr: runner.ErrUnsupported},
		{name: "extra non-canonical input port", bp: extraInputPromptBP, wantErr: runner.ErrUnsupported},
		{name: "extra non-canonical output port", bp: extraOutputSandboxBP, wantErr: runner.ErrUnsupported},
		{name: "multiple triggers", bp: multiTriggerBP, wantErr: runner.ErrUnsupported},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doubles := newTestDoubles()
			r := runner.New(doubles.handlers(), runner.Options{})

			if err := runner.ValidateBlueprint(tc.bp); !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateBlueprint() = %v, want %v", err, tc.wantErr)
			}
			if err := r.Register(tc.bp); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Register() = %v, want %v", err, tc.wantErr)
			}

			results, err := r.Deliver(context.Background(), deployFailureEvent("evt-1"))
			if err != nil {
				t.Fatalf("Deliver() error = %v", err)
			}
			if len(results) != 0 {
				t.Fatalf("Deliver() matched %d flows, want 0", len(results))
			}
			if doubles.totalCalls() != 0 {
				t.Fatalf("expected 0 stage calls, got %d: %v", doubles.totalCalls(), doubles.callOrder())
			}
		})
	}
}

func TestMissingHandlersAndDuplicateBlueprintFailWithoutSideEffects(t *testing.T) {
	bp := loadFixture(t)

	handlerCases := []struct {
		name     string
		handlers func(*testDoubles) runner.Handlers
	}{
		{
			name: "missing trigger handler",
			handlers: func(d *testDoubles) runner.Handlers {
				h := d.handlers()
				h.Trigger = nil
				return h
			},
		},
		{
			name: "missing sandbox handler",
			handlers: func(d *testDoubles) runner.Handlers {
				h := d.handlers()
				h.Sandbox = nil
				return h
			},
		},
		{
			name: "missing prompt handler",
			handlers: func(d *testDoubles) runner.Handlers {
				h := d.handlers()
				h.Prompt = nil
				return h
			},
		},
		{
			name: "missing create_pr handler",
			handlers: func(d *testDoubles) runner.Handlers {
				h := d.handlers()
				h.CreatePR = nil
				return h
			},
		},
	}

	for _, tc := range handlerCases {
		t.Run(tc.name, func(t *testing.T) {
			doubles := newTestDoubles()
			r := runner.New(tc.handlers(doubles), runner.Options{})

			if err := r.Register(bp); !errors.Is(err, runner.ErrMissingHandler) {
				t.Fatalf("Register() = %v, want ErrMissingHandler", err)
			}
			if doubles.totalCalls() != 0 {
				t.Fatalf("expected 0 stage calls, got %d", doubles.totalCalls())
			}
		})
	}

	t.Run("duplicate blueprint ID", func(t *testing.T) {
		doubles := newTestDoubles()
		r := runner.New(doubles.handlers(), runner.Options{})

		if err := r.Register(bp); err != nil {
			t.Fatalf("first Register(): %v", err)
		}
		if err := r.Register(bp); !errors.Is(err, runner.ErrDuplicateBlueprint) {
			t.Fatalf("second Register() = %v, want ErrDuplicateBlueprint", err)
		}
	})

	t.Run("prefix flow only requires handlers it uses", func(t *testing.T) {
		doubles := newTestDoubles()
		prefix := &blueprint.Blueprint{
			Version: blueprint.Version,
			ID:      "trigger-only",
			Nodes: []blueprint.Node{
				{ID: "t", Kind: blueprint.KindTrigger, Trigger: &blueprint.TriggerConfig{Event: "forge.branch.updated"}},
			},
		}

		r := runner.New(runner.Handlers{Trigger: doubles}, runner.Options{})
		if err := r.Register(prefix); err != nil {
			t.Fatalf("Register(prefix) = %v, want nil", err)
		}
	})
}

func TestMatchEventFilters(t *testing.T) {
	base := deployFailureEvent("evt-match")

	cases := []struct {
		name  string
		cfg   blueprint.TriggerConfig
		event stage.TriggerContext
		want  bool
	}{
		{
			name: "exact match with all filters",
			cfg: blueprint.TriggerConfig{
				Event: "forge.pipeline.completed",
				Filter: blueprint.EventFilter{
					Repositories:      []string{"Acme/*"},
					DefaultBranchOnly: true,
					Pipelines:         []string{"deploy"},
					Results:           []string{"failure"},
					Origins:           []string{"webhook", "poll"},
				},
			},
			event: base,
			want:  true,
		},
		{
			name: "event type mismatch",
			cfg: blueprint.TriggerConfig{
				Event: "forge.branch.updated",
			},
			event: base,
			want:  false,
		},
		{
			name: "repository glob mismatch",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Repositories: []string{"other/*"}},
			},
			event: base,
			want:  false,
		},
		{
			name: "default branch only rejects feature branch",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{DefaultBranchOnly: true},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Branch = "feat/demo"
				ev.DefaultBranch = false
				return ev
			}(),
			want: false,
		},
		{
			name: "branch single-star glob matches one segment only",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Branches: []string{"release/*"}},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Branch = "release/v1"
				return ev
			}(),
			want: true,
		},
		{
			name: "branch single-star glob rejects nested path",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Branches: []string{"release/*"}},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Branch = "release/v1/rc1"
				return ev
			}(),
			want: false,
		},
		{
			name: "branch doublestar glob matches nested path",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Branches: []string{"release/**"}},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Branch = "release/v1/rc1"
				return ev
			}(),
			want: true,
		},
		{
			name: "branch trailing doublestar rejects bare prefix",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Branches: []string{"release/**"}},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Branch = "release"
				return ev
			}(),
			want: false,
		},
		{
			name: "branch middle doublestar matches zero or more segments",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Branches: []string{"team/**/prod"}},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Branch = "team/prod"
				return ev
			}(),
			want: true,
		},
		{
			name: "pipeline filter fails when event has no pipeline context",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Pipelines: []string{"deploy"}},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Pipeline = nil
				return ev
			}(),
			want: false,
		},
		{
			name: "result filter rejects success pipeline",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Results: []string{"failure"}},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Pipeline = &stage.PipelineContext{ID: "9001", Name: "deploy", Result: "success"}
				return ev
			}(),
			want: false,
		},
		{
			name: "origin filter rejects published origin",
			cfg: blueprint.TriggerConfig{
				Event:  "forge.pipeline.completed",
				Filter: blueprint.EventFilter{Origins: []string{"webhook", "poll"}},
			},
			event: func() stage.TriggerContext {
				ev := base
				ev.Origin = "published"
				return ev
			}(),
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runner.MatchEvent(tc.cfg, tc.event); got != tc.want {
				t.Fatalf("MatchEvent() = %v, want %v", got, tc.want)
			}
		})
	}
}
