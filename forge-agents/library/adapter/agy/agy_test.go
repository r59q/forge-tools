package agy_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/adapter/agy"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
)

func baseTurn(session string, policy adapter.Policy) adapter.Turn {
	return adapter.Turn{
		Session: session,
		Model:   "gemini-4-neon",
		Effort:  "high",
		Policy:  policy,
		RunDir:  "/run/turn-1",
		Tools: adapter.Tools{
			URL:     "http://127.0.0.1:4321/mcp",
			Token:   "secret-turn-token",
			Timeout: 90 * time.Second,
		},
	}
}

func TestCheck(t *testing.T) {
	a := agy.Adapter{}
	cases := []struct {
		name   string
		model  string
		effort string
		policy adapter.Policy
		valid  bool
	}{
		{"defaults", "", "", adapter.Policy{Mode: adapter.ModeReadOnly}, true},
		{"edit_high", "gemini-4-neon", "high", adapter.Policy{Mode: adapter.ModeEdit}, true},
		{"full_xhigh", "gemini-4-hydrogen", "xhigh", adapter.Policy{Mode: adapter.ModeFull}, true},
		{"effort_none", "gemini-4-neon", "none", adapter.Policy{Mode: adapter.ModeReadOnly}, true},
		{"effort_max", "claude-opus-5-5", "max", adapter.Policy{Mode: adapter.ModeEdit}, true},
		{"effort_minimal_unsupported", "gemini-4-neon", "minimal", adapter.Policy{Mode: adapter.ModeEdit}, false},
		{"effort_ultra_unsupported", "gemini-4-neon", "ultra", adapter.Policy{Mode: adapter.ModeEdit}, false},
		{"model_flag_injection", "--model", "", adapter.Policy{Mode: adapter.ModeEdit}, false},
		{"model_space", "Gemini 4 Neon", "", adapter.Policy{Mode: adapter.ModeEdit}, false},
		{"unknown_mode", "", "", adapter.Policy{Mode: "auto"}, false},
		{"ask_rejected_read_only", "", "", adapter.Policy{Mode: adapter.ModeReadOnly, Ask: true}, false},
		{"ask_rejected_edit", "", "", adapter.Policy{Mode: adapter.ModeEdit, Ask: true}, false},
		{"ask_rejected_full", "", "", adapter.Policy{Mode: adapter.ModeFull, Ask: true}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := a.Check(c.model, c.effort, c.policy)
			if (err == nil) != c.valid {
				t.Fatalf("Check(%q, %q, %+v) = %v, want valid=%v", c.model, c.effort, c.policy, err, c.valid)
			}
			if !c.valid && !errors.Is(err, adapter.ErrInvalid) {
				t.Errorf("error %v does not wrap ErrInvalid", err)
			}
		})
	}
}

func TestCommandPoliciesAndMCP(t *testing.T) {
	a := agy.Adapter{}

	type settingsDoc struct {
		AgentMode               string `json:"agentMode"`
		ToolPermission          string `json:"toolPermission"`
		AllowNonWorkspaceAccess bool   `json:"allowNonWorkspaceAccess"`
		EnableTerminalSandbox   bool   `json:"enableTerminalSandbox"`
		DisableSlashCommands    bool   `json:"disableSlashCommands"`
		Permissions             struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	type mcpDoc struct {
		MCPServers map[string]struct {
			ServerURL      string                     `json:"serverUrl"`
			Headers        map[string]string          `json:"headers"`
			TimeoutSeconds int64                      `json:"timeoutSeconds"`
			EnabledTools   []string                   `json:"enabledTools"`
			Tools          map[string]map[string]bool `json:"tools"`
		} `json:"mcpServers"`
	}

	modes := []struct {
		mode          string
		wantFlag      string
		forbidFlag    string
		wantAgentMode string
		wantToolPerm  string
		wantNonWS     bool
		wantDenyRules []string
	}{
		{
			mode:          adapter.ModeReadOnly,
			forbidFlag:    "--dangerously-skip-permissions",
			wantAgentMode: "",
			wantToolPerm:  "request-review",
			wantNonWS:     false,
			wantDenyRules: []string{"write_file(*)", "command(*)", "read_url(*)", "execute_url(*)", "read_file(/run/turn-1)"},
		},
		{
			mode:          adapter.ModeEdit,
			wantFlag:      "accept-edits",
			forbidFlag:    "--dangerously-skip-permissions",
			wantAgentMode: "accept-edits",
			wantToolPerm:  "request-review",
			wantNonWS:     false,
			wantDenyRules: []string{"command(*)", "read_url(*)", "execute_url(*)", "read_file(/run/turn-1)"},
		},
		{
			mode:          adapter.ModeFull,
			wantFlag:      "--dangerously-skip-permissions",
			forbidFlag:    "--mode",
			wantAgentMode: "",
			wantToolPerm:  "always-proceed",
			wantNonWS:     true,
			wantDenyRules: []string{"read_file(/run/turn-1)"},
		},
	}

	for _, tc := range modes {
		t.Run(tc.mode, func(t *testing.T) {
			inv, err := a.Command(baseTurn("", adapter.Policy{Mode: tc.mode}))
			if err != nil {
				t.Fatal(err)
			}
			for _, arg := range inv.Args {
				if strings.Contains(arg, "secret-turn-token") {
					t.Fatalf("secret leaked in arg %q", arg)
				}
			}
			if len(inv.Env) != 0 {
				t.Errorf("unexpected env: %q", inv.Env)
			}
			if slices.Contains(inv.Args, "--continue") || slices.Contains(inv.Args, "-c") ||
				slices.Contains(inv.Args, "--conversation") || slices.Contains(inv.Args, "--resume") {
				t.Errorf("initial turn must not resume: %q", inv.Args)
			}
			if tc.wantFlag != "" && !slices.Contains(inv.Args, tc.wantFlag) {
				t.Errorf("args %q missing %q", inv.Args, tc.wantFlag)
			}
			if tc.forbidFlag != "" && slices.Contains(inv.Args, tc.forbidFlag) {
				t.Errorf("args %q must not contain %q", inv.Args, tc.forbidFlag)
			}

			var s settingsDoc
			if err := json.Unmarshal(inv.Files["settings.json"], &s); err != nil {
				t.Fatalf("settings.json: %v", err)
			}
			if s.AgentMode != tc.wantAgentMode || s.ToolPermission != tc.wantToolPerm ||
				s.AllowNonWorkspaceAccess != tc.wantNonWS || !s.DisableSlashCommands || s.EnableTerminalSandbox {
				t.Errorf("settings = %+v", s)
			}
			if !slices.Equal(s.Permissions.Deny, tc.wantDenyRules) {
				t.Errorf("deny = %q, want %q", s.Permissions.Deny, tc.wantDenyRules)
			}
			if slices.Contains(s.Permissions.Allow, "mcp(forge-agents/approve)") {
				t.Errorf("approve tool must not be allowed: %q", s.Permissions.Allow)
			}
			if !slices.Contains(s.Permissions.Allow, "mcp(forge-agents/ask_user)") ||
				!slices.Contains(s.Permissions.Allow, "mcp(forge-agents/spawn_agent)") {
				t.Errorf("scoped tools missing from allow: %q", s.Permissions.Allow)
			}

			var m mcpDoc
			if err := json.Unmarshal(inv.Files[".agents/mcp_config.json"], &m); err != nil {
				t.Fatalf("mcp_config.json: %v", err)
			}
			srv, ok := m.MCPServers[adapter.ServerName]
			if !ok {
				t.Fatalf("missing %s MCP server", adapter.ServerName)
			}
			if srv.ServerURL != "http://127.0.0.1:4321/mcp" ||
				srv.Headers["Authorization"] != "Bearer secret-turn-token" ||
				srv.TimeoutSeconds != 90 {
				t.Errorf("mcp server = %+v", srv)
			}
			if slices.Contains(srv.EnabledTools, adapter.ToolApprove) {
				t.Errorf("approve tool must not be enabled: %q", srv.EnabledTools)
			}
			for _, name := range []string{adapter.ToolAsk, adapter.ToolSpawn, adapter.ToolList, adapter.ToolSend, adapter.ToolWait, adapter.ToolStop} {
				if !slices.Contains(srv.EnabledTools, name) || !srv.Tools[name]["eager"] {
					t.Errorf("tool %q not enabled eagerly: %+v", name, srv)
				}
			}
		})
	}
}

func TestCommandValidationAndTimeoutRounding(t *testing.T) {
	a := agy.Adapter{}

	bad := []adapter.Turn{
		func() adapter.Turn { tr := baseTurn("", adapter.Policy{Mode: adapter.ModeEdit, Ask: true}); return tr }(),
		func() adapter.Turn { tr := baseTurn("--evil", adapter.Policy{Mode: adapter.ModeEdit}); return tr }(),
		func() adapter.Turn { tr := baseTurn("bad id", adapter.Policy{Mode: adapter.ModeEdit}); return tr }(),
		func() adapter.Turn {
			tr := baseTurn("", adapter.Policy{Mode: adapter.ModeEdit})
			tr.RunDir = ""
			return tr
		}(),
		func() adapter.Turn {
			tr := baseTurn("", adapter.Policy{Mode: adapter.ModeEdit})
			tr.RunDir = "/run/bad(dir)"
			return tr
		}(),
		func() adapter.Turn {
			tr := baseTurn("", adapter.Policy{Mode: adapter.ModeEdit})
			tr.Tools.URL = ""
			return tr
		}(),
		func() adapter.Turn {
			tr := baseTurn("", adapter.Policy{Mode: adapter.ModeEdit})
			tr.Tools.Token = ""
			return tr
		}(),
	}
	for i, tr := range bad {
		if _, err := a.Command(tr); !errors.Is(err, adapter.ErrInvalid) {
			t.Errorf("case %d: err = %v, want ErrInvalid", i, err)
		}
	}

	short := baseTurn("conv-123", adapter.Policy{Mode: adapter.ModeReadOnly})
	short.Tools.Timeout = 250 * time.Millisecond
	inv, err := a.Command(short)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(inv.Files[".agents/mcp_config.json"]), `"timeoutSeconds":1`) {
		t.Errorf("sub-second timeout did not round up to 1s: %s", inv.Files[".agents/mcp_config.json"])
	}
	idx := slices.Index(inv.Args, "--conversation")
	if idx < 0 || idx+1 >= len(inv.Args) || inv.Args[idx+1] != "conv-123" {
		t.Errorf("missing --conversation conv-123 in %q", inv.Args)
	}
}

func TestParseDeduplicatesAndHandlesResumedUsage(t *testing.T) {
	a := agy.Adapter{}
	var s adapter.Stream

	lines := []string{
		`{"event":"init","conversation_id":"conv-2","init":{"cwd":"/work","permission_mode":"request-review"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":8,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":9,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"a.go"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":9,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"a.go"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":9,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"a.go"},"output":"package main"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":9,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"a.go"},"output":"package main"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":10,"state":"ACTIVE","step_type":"agent_response","text_delta":"Updated "}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":10,"state":"DONE","step_type":"agent_response","text_delta":"summary.\n","usage":{"input_tokens":300,"output_tokens":15,"thinking_tokens":5,"cache_read_tokens":200,"total_tokens":315}}}`,
		`{"event":"result","result":{"conversation_id":"conv-2","status":"SUCCESS","response":"Updated summary.\n","num_turns":2,"usage":{"input_tokens":1300,"output_tokens":115,"thinking_tokens":25,"cache_read_tokens":1200,"total_tokens":1415}}}`,
		`{"event":"result","result":{"conversation_id":"conv-2","status":"SUCCESS","response":"Duplicate result\n","num_turns":2}}`,
	}
	for _, line := range lines {
		if err := a.Parse(&s, []byte(line)); err != nil {
			t.Fatalf("Parse(%s): %v", line, err)
		}
	}
	s.Close()
	events := s.Take()
	if s.Session() != "conv-2" || !s.HasResult() {
		t.Fatalf("session=%q result=%v", s.Session(), s.HasResult())
	}
	var kinds []transcript.Kind
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	wantKinds := []transcript.Kind{
		transcript.KindToolCall,
		transcript.KindToolResult,
		transcript.KindMessage,
		transcript.KindUsage,
		transcript.KindResult,
	}
	if !slices.Equal(kinds, wantKinds) {
		t.Fatalf("kinds = %v, want %v", kinds, wantKinds)
	}
	if events[2].Text != "Updated summary.\n" {
		t.Errorf("message = %q", events[2].Text)
	}
	// Turn 2 usage must reflect only step 10 (300 uncached + 200 cached = 500 input), not cumulative result.usage.
	wantUsage := transcript.Usage{InputTokens: 500, OutputTokens: 15, CachedTokens: 200}
	if events[3].Usage == nil || *events[3].Usage != wantUsage {
		t.Errorf("usage = %+v, want %+v", events[3].Usage, wantUsage)
	}
	if events[4].Status != transcript.StatusSuccess || events[4].Text != "Updated summary.\n" {
		t.Errorf("result = %+v", events[4])
	}
}

func TestParseRejectsMalformedAndNonStreamLines(t *testing.T) {
	a := agy.Adapter{}
	var s adapter.Stream
	for _, bad := range []string{
		"warning: --mode auto is not available",
		`AGY_ERROR: {"short_error":"boom"}`,
		`{"unrelated":true}`,
		`not json`,
	} {
		if err := a.Parse(&s, []byte(bad)); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", bad)
		}
	}
	if len(s.Take()) != 0 {
		t.Fatal("malformed lines emitted events")
	}
}

func TestParseEdgeCases(t *testing.T) {
	a := agy.Adapter{}

	t.Run("result_only_turn_1_uses_result_usage_and_response", func(t *testing.T) {
		var s adapter.Stream
		line := `{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"final answer","num_turns":1,"usage":{"input_tokens":70,"output_tokens":12,"cache_read_tokens":30,"total_tokens":82}}}`
		if err := a.Parse(&s, []byte(line)); err != nil {
			t.Fatal(err)
		}
		events := s.Take()
		if len(events) != 2 || events[0].Kind != transcript.KindUsage || events[1].Kind != transcript.KindResult {
			t.Fatalf("events = %+v", events)
		}
		wantUsage := transcript.Usage{InputTokens: 100, OutputTokens: 12, CachedTokens: 30}
		if *events[0].Usage != wantUsage {
			t.Errorf("usage = %+v, want %+v", events[0].Usage, wantUsage)
		}
		if events[1].Text != "final answer" || events[1].Status != transcript.StatusSuccess {
			t.Errorf("result = %+v", events[1])
		}
	})

	t.Run("resumed_turn_without_step_usage_skips_cumulative_result_usage", func(t *testing.T) {
		var s adapter.Stream
		line := `{"event":"result","result":{"conversation_id":"c2","status":"SUCCESS","response":"ok","num_turns":2,"usage":{"input_tokens":500,"output_tokens":50}}}`
		if err := a.Parse(&s, []byte(line)); err != nil {
			t.Fatal(err)
		}
		events := s.Take()
		if len(events) != 1 || events[0].Kind != transcript.KindResult {
			t.Fatalf("expected only result event, got %+v", events)
		}
	})

	t.Run("tool_done_without_active_and_error_fallbacks", func(t *testing.T) {
		var s adapter.Stream
		lines := []string{
			`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"pwd"},"output":"/work\n"}}}`,
			`{"event":"step_update","step_update":{"step_index":2,"state":"ERROR","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","error":{"type":"PERMISSION_DENIED"}}}}`,
			`{"event":"step_update","step_update":{"step_index":3,"state":"CANCELED","step_type":"tool","tool_name":"run_command"}}`,
		}
		for _, l := range lines {
			if err := a.Parse(&s, []byte(l)); err != nil {
				t.Fatal(err)
			}
		}
		events := s.Take()
		if len(events) != 6 {
			t.Fatalf("got %d events: %+v", len(events), events)
		}
		if events[0].Kind != transcript.KindToolCall || events[1].Kind != transcript.KindToolResult || events[1].Text != "/work\n" || events[1].IsError {
			t.Errorf("step 1 = %+v, %+v", events[0], events[1])
		}
		if !events[3].IsError || events[3].Text != "PERMISSION_DENIED" {
			t.Errorf("step 2 result = %+v", events[3])
		}
		if !events[5].IsError || events[5].Text != "canceled" {
			t.Errorf("step 3 result = %+v", events[5])
		}
	})

	t.Run("failure_text_fallback_order", func(t *testing.T) {
		cases := []struct {
			line string
			want string
		}{
			{`{"event":"result","result":{"status":"ERROR","error":"bad key","finished_reason":"error"}}`, "bad key"},
			{`{"event":"result","result":{"status":"ERROR","finished_reason":"print_timeout"}}`, "print_timeout"},
			{`{"event":"result","result":{"status":"INTERRUPTED"}}`, "interrupted"},
			{`{"event":"result","result":{}}`, "turn failed"},
		}
		for _, c := range cases {
			var s adapter.Stream
			if err := a.Parse(&s, []byte(c.line)); err != nil {
				t.Fatal(err)
			}
			events := s.Take()
			if len(events) != 2 || events[0].Kind != transcript.KindError || events[0].Text != c.want ||
				events[1].Kind != transcript.KindResult || events[1].Status != transcript.StatusError || events[1].Text != c.want {
				t.Errorf("%s => %+v, want %q", c.line, events, c.want)
			}
		}
	})
}
