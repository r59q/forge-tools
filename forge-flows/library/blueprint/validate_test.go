package blueprint_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-flows/library/blueprint"
)

func assertProblem(t *testing.T, bp *blueprint.Blueprint, wantPathSubstr, wantMsgSubstr string) {
	t.Helper()

	err := bp.Validate()
	if !errors.Is(err, blueprint.ErrInvalid) {
		t.Fatalf("Validate() = %v, want ErrInvalid", err)
	}

	problems := blueprint.ProblemsOf(err)
	for _, p := range problems {
		if strings.Contains(p.Path, wantPathSubstr) && strings.Contains(p.Message, wantMsgSubstr) {
			return
		}
	}

	t.Fatalf("no problem matching path~%q msg~%q in:\n%s", wantPathSubstr, wantMsgSubstr, err)
}

func validMinimalFlow() *blueprint.Blueprint {
	return &blueprint.Blueprint{
		Version: blueprint.Version,
		ID:      "minimal-flow",
		Nodes: []blueprint.Node{
			{
				ID:      "trig",
				Kind:    blueprint.KindTrigger,
				Trigger: &blueprint.TriggerConfig{Event: "forge.pipeline.completed"},
			},
			{
				ID:      "box",
				Kind:    blueprint.KindSandbox,
				Sandbox: &blueprint.SandboxConfig{Profile: "standard"},
			},
			{
				ID:     "ask",
				Kind:   blueprint.KindPrompt,
				Prompt: &blueprint.PromptConfig{Prompt: "Fix the broken deployment"},
			},
			{
				ID:       "pr",
				Kind:     blueprint.KindCreatePR,
				CreatePR: &blueprint.CreatePRConfig{Draft: true},
			},
		},
		Connections: []blueprint.Connection{
			{
				ID:   "c1",
				From: blueprint.Endpoint{Node: "trig", Port: blueprint.PortContext},
				To:   blueprint.Endpoint{Node: "box", Port: blueprint.PortTrigger},
			},
			{
				ID:   "c2",
				From: blueprint.Endpoint{Node: "box", Port: blueprint.PortSandbox},
				To:   blueprint.Endpoint{Node: "ask", Port: blueprint.PortSandbox},
			},
			{
				ID:   "c3",
				From: blueprint.Endpoint{Node: "ask", Port: blueprint.PortFix},
				To:   blueprint.Endpoint{Node: "pr", Port: blueprint.PortFix},
			},
		},
	}
}

func TestValidateDuplicateIdentities(t *testing.T) {
	t.Run("duplicate node id", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Nodes = append(bp.Nodes, blueprint.Node{
			ID:      "trig",
			Kind:    blueprint.KindTrigger,
			Trigger: &blueprint.TriggerConfig{Event: "forge.branch.updated"},
		})
		assertProblem(t, bp, "nodes.trig.id", "duplicate node id")
	})

	t.Run("duplicate input port name", func(t *testing.T) {
		bp := &blueprint.Blueprint{
			Version: blueprint.Version,
			ID:      "dup-in",
			Nodes: []blueprint.Node{
				{
					ID:     "join",
					Kind:   blueprint.KindCustom,
					Custom: &blueprint.CustomConfig{Type: "join"},
					Inputs: []blueprint.Port{
						{Name: "log", Kind: blueprint.PortKindLog},
						{Name: "log", Kind: blueprint.PortKindLog},
					},
				},
			},
		}
		assertProblem(t, bp, "nodes.join.inputs.log.name", "duplicate port name")
	})

	t.Run("duplicate output port name", func(t *testing.T) {
		bp := &blueprint.Blueprint{
			Version: blueprint.Version,
			ID:      "dup-out",
			Nodes: []blueprint.Node{
				{
					ID:     "script",
					Kind:   blueprint.KindCustom,
					Custom: &blueprint.CustomConfig{Type: "script"},
					Outputs: []blueprint.Port{
						{Name: "out", Kind: blueprint.PortKindLog},
						{Name: "out", Kind: blueprint.PortKindEvidence},
					},
				},
			},
		}
		assertProblem(t, bp, "nodes.script.outputs.out.name", "duplicate port name")
	})

	t.Run("duplicate connection id", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Connections[1].ID = "c1"
		assertProblem(t, bp, "connections.c1.id", "duplicate connection id")
	})

	t.Run("duplicate connection to same input port", func(t *testing.T) {
		bp := &blueprint.Blueprint{
			Version: blueprint.Version,
			ID:      "dup-input-wire",
			Nodes: []blueprint.Node{
				{
					ID:      "a",
					Kind:    blueprint.KindCustom,
					Custom:  &blueprint.CustomConfig{Type: "script"},
					Outputs: []blueprint.Port{{Name: "logs", Kind: blueprint.PortKindLog}},
				},
				{
					ID:      "b",
					Kind:    blueprint.KindCustom,
					Custom:  &blueprint.CustomConfig{Type: "script"},
					Outputs: []blueprint.Port{{Name: "logs", Kind: blueprint.PortKindLog}},
				},
				{
					ID:     "join",
					Kind:   blueprint.KindCustom,
					Custom: &blueprint.CustomConfig{Type: "join"},
					Inputs: []blueprint.Port{
						{Name: "first", Kind: blueprint.PortKindLog, Required: true},
						{Name: "second", Kind: blueprint.PortKindLog},
					},
				},
			},
			Connections: []blueprint.Connection{
				{From: blueprint.Endpoint{Node: "a", Port: "logs"}, To: blueprint.Endpoint{Node: "join", Port: "first"}},
				{From: blueprint.Endpoint{Node: "b", Port: "logs"}, To: blueprint.Endpoint{Node: "join", Port: "first"}},
			},
		}
		assertProblem(t, bp, "connections[1].to", "already connected")
	})
}

func TestValidateMissingEndpoints(t *testing.T) {
	t.Run("unknown source node", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Connections[0].From.Node = "missing"
		assertProblem(t, bp, "connections.c1.from.node", "unknown node")
	})

	t.Run("unknown target node", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Connections[0].To.Node = "missing"
		assertProblem(t, bp, "connections.c1.to.node", "unknown node")
	})

	t.Run("unknown output port", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Connections[0].From.Port = "nope"
		assertProblem(t, bp, "connections.c1.from.port", "unknown output port")
	})

	t.Run("input port used as source", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Connections[1].From.Port = blueprint.PortTrigger
		assertProblem(t, bp, "connections.c2.from.port", "input port, not an output port")
	})

	t.Run("output port used as target", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Connections[1].To.Port = blueprint.PortFix
		assertProblem(t, bp, "connections.c2.to.port", "output port, not an input port")
	})

	t.Run("missing required input connection", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Connections = bp.Connections[:2]
		assertProblem(t, bp, "nodes.pr.inputs.fix", "required input port is not connected")
	})
}

func TestValidateIncompatibleConnections(t *testing.T) {
	t.Run("trigger output wired to sandbox input", func(t *testing.T) {
		bp := validMinimalFlow()
		bp.Connections[1] = blueprint.Connection{
			ID:   "wrong-kind",
			From: blueprint.Endpoint{Node: "trig", Port: blueprint.PortContext},
			To:   blueprint.Endpoint{Node: "ask", Port: blueprint.PortSandbox},
		}
		assertProblem(t, bp, "connections.wrong-kind", "incompatible port kinds")
	})

	t.Run("evidence output wired to log input", func(t *testing.T) {
		bp := &blueprint.Blueprint{
			Version: blueprint.Version,
			ID:      "bad-evidence-to-log",
			Nodes: []blueprint.Node{
				{
					ID:     "script",
					Kind:   blueprint.KindCustom,
					Custom: &blueprint.CustomConfig{Type: "script"},
					Outputs: []blueprint.Port{
						{Name: "logs", Kind: blueprint.PortKindLog},
						{Name: "workspace", Kind: blueprint.PortKindEvidence},
					},
				},
				{
					ID:     "join",
					Kind:   blueprint.KindCustom,
					Custom: &blueprint.CustomConfig{Type: "join"},
					Inputs: []blueprint.Port{
						{Name: "left_log", Kind: blueprint.PortKindLog, Required: true},
					},
				},
			},
			Connections: []blueprint.Connection{
				{
					ID:   "mismatch",
					From: blueprint.Endpoint{Node: "script", Port: "workspace"},
					To:   blueprint.Endpoint{Node: "join", Port: "left_log"},
				},
			},
		}
		assertProblem(t, bp, "connections.mismatch", "incompatible port kinds")
	})
}

func TestValidateInvalidNodeConfigurations(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*blueprint.Blueprint)
		path    string
		message string
	}{
		{
			name:    "bad schema version",
			mutate:  func(bp *blueprint.Blueprint) { bp.Version = "v2" },
			path:    "version",
			message: "must be v1",
		},
		{
			name:    "unknown node kind",
			mutate:  func(bp *blueprint.Blueprint) { bp.Nodes[0].Kind = "bogus" },
			path:    "nodes.trig.kind",
			message: "unknown node kind",
		},
		{
			name:    "missing config block",
			mutate:  func(bp *blueprint.Blueprint) { bp.Nodes[2].Prompt = nil },
			path:    "nodes.ask.prompt",
			message: "is required",
		},
		{
			name: "mismatched config block",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[0].Prompt = &blueprint.PromptConfig{Prompt: "wrong"}
			},
			path:    "nodes.trig.prompt",
			message: "not allowed for kind",
		},
		{
			name:    "invalid trigger event",
			mutate:  func(bp *blueprint.Blueprint) { bp.Nodes[0].Trigger.Event = "BAD EVENT" },
			path:    "nodes.trig.trigger.event",
			message: "invalid event type",
		},
		{
			name: "default branch combined with explicit branches",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[0].Trigger.Filter.DefaultBranchOnly = true
				bp.Nodes[0].Trigger.Filter.Branches = []string{"main"}
			},
			path:    "nodes.trig.trigger.filter.branches",
			message: "cannot be combined with default_branch_only",
		},
		{
			name: "unknown filter result",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[0].Trigger.Filter.Results = []string{"exploded"}
			},
			path:    "nodes.trig.trigger.filter.results[0]",
			message: "unknown pipeline result",
		},
		{
			name: "unknown filter origin",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[0].Trigger.Filter.Origins = []string{"email"}
			},
			path:    "nodes.trig.trigger.filter.origins[0]",
			message: "unknown event origin",
		},
		{
			name: "stable sandbox with ttl",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[1].Sandbox.Segment = "stable"
				bp.Nodes[1].Sandbox.TTLMinutes = 30
			},
			path:    "nodes.box.sandbox.ttl_minutes",
			message: "forbidden for stable sandboxes",
		},
		{
			name: "empty sandbox shape",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[1].Sandbox.Profile = ""
				bp.Nodes[1].Sandbox.Image = ""
			},
			path:    "nodes.box.sandbox",
			message: "must set image or profile",
		},
		{
			name:    "empty prompt text",
			mutate:  func(bp *blueprint.Blueprint) { bp.Nodes[2].Prompt.Prompt = "   " },
			path:    "nodes.ask.prompt.prompt",
			message: "is required",
		},
		{
			name:    "invalid prompt policy mode",
			mutate:  func(bp *blueprint.Blueprint) { bp.Nodes[2].Prompt.PolicyMode = "root" },
			path:    "nodes.ask.prompt.policy_mode",
			message: "must be",
		},
		{
			name:    "invalid prompt model flag injection",
			mutate:  func(bp *blueprint.Blueprint) { bp.Nodes[2].Prompt.Model = "--exec=bad" },
			path:    "nodes.ask.prompt.model",
			message: "invalid model name",
		},
		{
			name:    "invalid PR branch prefix",
			mutate:  func(bp *blueprint.Blueprint) { bp.Nodes[3].CreatePR.BranchPrefix = "bad..prefix" },
			path:    "nodes.pr.create_pr.branch_prefix",
			message: "invalid git branch prefix",
		},
		{
			name:    "invalid PR target branch",
			mutate:  func(bp *blueprint.Blueprint) { bp.Nodes[3].CreatePR.TargetBranch = "main.lock" },
			path:    "nodes.pr.create_pr.target_branch",
			message: "invalid git branch name",
		},
		{
			name: "trigger cannot declare input ports",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[0].Inputs = []blueprint.Port{{Name: "in", Kind: blueprint.PortKindLog}}
			},
			path:    "nodes.trig.inputs",
			message: "trigger nodes cannot declare input ports",
		},
		{
			name: "output port cannot be required",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[0].Outputs = []blueprint.Port{
					{Name: blueprint.PortContext, Kind: blueprint.PortKindTrigger, Required: true},
				}
			},
			path:    "nodes.trig.outputs.context.required",
			message: "output ports cannot be marked required",
		},
		{
			name: "canonical port redefined with wrong kind",
			mutate: func(bp *blueprint.Blueprint) {
				bp.Nodes[1].Inputs = []blueprint.Port{
					{Name: blueprint.PortTrigger, Kind: blueprint.PortKindLog, Required: true},
				}
			},
			path:    "nodes.box.inputs.trigger.kind",
			message: "canonical port",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bp := validMinimalFlow()
			tc.mutate(bp)
			assertProblem(t, bp, tc.path, tc.message)
		})
	}
}

func TestValidateCycles(t *testing.T) {
	t.Run("self loop", func(t *testing.T) {
		bp := &blueprint.Blueprint{
			Version: blueprint.Version,
			ID:      "self-loop",
			Nodes: []blueprint.Node{
				{
					ID:      "loop",
					Kind:    blueprint.KindCustom,
					Custom:  &blueprint.CustomConfig{Type: "script"},
					Inputs:  []blueprint.Port{{Name: "in", Kind: blueprint.PortKindLog}},
					Outputs: []blueprint.Port{{Name: "out", Kind: blueprint.PortKindLog}},
				},
			},
			Connections: []blueprint.Connection{
				{ID: "self", From: blueprint.Endpoint{Node: "loop", Port: "out"}, To: blueprint.Endpoint{Node: "loop", Port: "in"}},
			},
		}
		assertProblem(t, bp, "connections.self", "cannot connect to itself")
	})

	t.Run("three-node cycle", func(t *testing.T) {
		bp := &blueprint.Blueprint{
			Version: blueprint.Version,
			ID:      "three-cycle",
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
				{
					ID:      "c",
					Kind:    blueprint.KindCustom,
					Custom:  &blueprint.CustomConfig{Type: "script"},
					Inputs:  []blueprint.Port{{Name: "in", Kind: blueprint.PortKindLog}},
					Outputs: []blueprint.Port{{Name: "out", Kind: blueprint.PortKindLog}},
				},
			},
			Connections: []blueprint.Connection{
				{From: blueprint.Endpoint{Node: "a", Port: "out"}, To: blueprint.Endpoint{Node: "b", Port: "in"}},
				{From: blueprint.Endpoint{Node: "b", Port: "out"}, To: blueprint.Endpoint{Node: "c", Port: "in"}},
				{From: blueprint.Endpoint{Node: "c", Port: "out"}, To: blueprint.Endpoint{Node: "a", Port: "in"}},
			},
		}
		assertProblem(t, bp, "connections", "a -> b -> c -> a")
	})
}
