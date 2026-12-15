// Package agy drives the Google Antigravity CLI (agy 1.5.31) headlessly with
// `agy --input-format text --output-format stream-json`.
//
// In agy 1.5.31, --print takes an inline prompt argument and ignores standard
// input; omitting --print with --input-format text reads the prompt from
// standard input in print mode. Headless runs cannot pause for interactive
// tool approvals, so policy modes are enforced up front through a per-turn
// --settings file and Policy.Ask is rejected.
package agy

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/adapter"
	"github.com/r59q/forge-tools/forge-agents/library/transcript"
)

// Name is the client name.
const Name = "agy"

const (
	settingsFile  = "settings.json"
	mcpFile       = ".agents/mcp_config.json"
	stateActive   = "ACTIVE"
	stateDone     = "DONE"
	statusSuccess = "SUCCESS"
)

// Adapter drives Antigravity CLI.
type Adapter struct{}

// Check validates model, reasoning effort and policy for Antigravity CLI.
func (Adapter) Check(model, effort string, policy adapter.Policy) error {
	if err := adapter.CheckModel(model); err != nil {
		return err
	}
	if err := adapter.CheckEffort(effort, "none", "low", "medium", "high", "xhigh", "max"); err != nil {
		return err
	}
	return policy.CheckUpFront()
}

// Command builds an agy invocation for a turn. The prompt comes on standard
// input; policy overrides and scoped MCP settings live in the private run dir.
func (a Adapter) Command(turn adapter.Turn) (adapter.Invocation, error) {
	if err := a.Check(turn.Model, turn.Effort, turn.Policy); err != nil {
		return adapter.Invocation{}, err
	}
	if err := checkSession(turn.Session); err != nil {
		return adapter.Invocation{}, err
	}
	runDir, err := checkRunDir(turn.RunDir)
	if err != nil {
		return adapter.Invocation{}, err
	}
	if err := checkTools(turn.Tools); err != nil {
		return adapter.Invocation{}, err
	}
	mcpConfig, err := marshalMCP(turn.Tools)
	if err != nil {
		return adapter.Invocation{}, fmt.Errorf("agy: mcp config: %w", err)
	}
	settings, err := marshalSettings(turn.Policy.Mode, runDir)
	if err != nil {
		return adapter.Invocation{}, fmt.Errorf("agy: settings: %w", err)
	}
	args := []string{
		"--input-format", "text",
		"--output-format", "stream-json",
		"--disable-slash-commands",
		"--settings", filepath.Join(runDir, settingsFile),
		"--add-dir", runDir,
	}
	if turn.Session != "" {
		args = append(args, "--conversation", turn.Session)
	}
	if turn.Model != "" {
		args = append(args, "--model", turn.Model)
	}
	if turn.Effort != "" {
		args = append(args, "--effort", turn.Effort)
	}
	switch turn.Policy.Mode {
	case adapter.ModeEdit:
		args = append(args, "--mode", "accept-edits")
	case adapter.ModeFull:
		args = append(args, "--dangerously-skip-permissions")
	}
	return adapter.Invocation{
		Args:  args,
		Files: map[string][]byte{settingsFile: settings, mcpFile: mcpConfig},
	}, nil
}

func isControlOrSpace(r rune) bool {
	return r <= ' ' || r == 0x7f
}

func checkSession(session string) error {
	if session == "" {
		return nil
	}
	if strings.HasPrefix(session, "-") || strings.ContainsFunc(session, isControlOrSpace) {
		return fmt.Errorf("%w: session %q", adapter.ErrInvalid, session)
	}
	return nil
}

func checkRunDir(dir string) (string, error) {
	clean := filepath.Clean(dir)
	if dir == "" || clean == "." || strings.ContainsAny(clean, "()\r\n\x00") {
		return "", fmt.Errorf("%w: run directory %q", adapter.ErrInvalid, dir)
	}
	if filepath.IsAbs(clean) {
		return clean, nil
	}
	abs, err := filepath.Abs(clean)
	if err != nil || strings.ContainsAny(abs, "()\r\n\x00") {
		return "", fmt.Errorf("%w: run directory %q", adapter.ErrInvalid, dir)
	}
	return abs, nil
}

func checkTools(tools adapter.Tools) error {
	if tools.URL == "" || tools.Token == "" ||
		strings.ContainsFunc(tools.URL, isControlOrSpace) ||
		strings.ContainsFunc(tools.Token, isControlOrSpace) {
		return fmt.Errorf("%w: scoped MCP endpoint and token are required", adapter.ErrInvalid)
	}
	return nil
}

func scopedTools() []string {
	return []string{
		adapter.ToolAsk,
		adapter.ToolSpawn,
		adapter.ToolList,
		adapter.ToolSend,
		adapter.ToolWait,
		adapter.ToolStop,
	}
}

func marshalMCP(tools adapter.Tools) ([]byte, error) {
	names := scopedTools()
	eager := make(map[string]map[string]bool, len(names))
	for _, name := range names {
		eager[name] = map[string]bool{"eager": true}
	}
	server := map[string]any{
		"serverUrl":    tools.URL,
		"headers":      map[string]string{"Authorization": "Bearer " + tools.Token},
		"enabledTools": names,
		"tools":        eager,
	}
	if tools.Timeout > 0 {
		server["timeoutSeconds"] = max(int64(1), int64((tools.Timeout+time.Second-1)/time.Second))
	}
	return json.Marshal(map[string]any{"mcpServers": map[string]any{adapter.ServerName: server}})
}

func marshalSettings(mode, runDir string) ([]byte, error) {
	names := scopedTools()
	allow := make([]string, 0, len(names))
	for _, name := range names {
		allow = append(allow, "mcp("+adapter.ServerName+"/"+name+")")
	}
	denyRunDir := "read_file(" + filepath.ToSlash(runDir) + ")"
	var (
		agentMode      string
		toolPermission = "request-review"
		nonWorkspace   = false
		deny           []string
	)
	switch mode {
	case adapter.ModeReadOnly:
		deny = []string{"write_file(*)", "command(*)", "read_url(*)", "execute_url(*)", denyRunDir}
	case adapter.ModeEdit:
		agentMode = "accept-edits"
		deny = []string{"command(*)", "read_url(*)", "execute_url(*)", denyRunDir}
	case adapter.ModeFull:
		toolPermission = "always-proceed"
		nonWorkspace = true
		deny = []string{denyRunDir}
	}
	return json.Marshal(map[string]any{
		"agentMode":               agentMode,
		"toolPermission":          toolPermission,
		"allowNonWorkspaceAccess": nonWorkspace,
		"enableTerminalSandbox":   false,
		"disableSlashCommands":    true,
		"permissions": map[string]any{
			"allow": allow,
			"deny":  deny,
		},
	})
}

type envelope struct {
	Event          string       `json:"event"`
	ConversationID string       `json:"conversation_id"`
	StepUpdate     *stepUpdate  `json:"step_update"`
	Result         *resultEvent `json:"result"`
}

type stepUpdate struct {
	ConversationID string    `json:"conversation_id"`
	StepIndex      int       `json:"step_index"`
	State          string    `json:"state"`
	StepType       string    `json:"step_type"`
	ToolName       string    `json:"tool_name"`
	TextDelta      string    `json:"text_delta"`
	Usage          *usage    `json:"usage"`
	ToolInfo       *toolInfo `json:"tool_info"`
}

type toolInfo struct {
	Name       string          `json:"name"`
	Parameters json.RawMessage `json:"parameters"`
	Output     json.RawMessage `json:"output"`
	Error      *toolError      `json:"error"`
}

type toolError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type usage struct {
	Input     int64 `json:"input_tokens"`
	Output    int64 `json:"output_tokens"`
	Thinking  int64 `json:"thinking_tokens"`
	CacheRead int64 `json:"cache_read_tokens"`
	Total     int64 `json:"total_tokens"`
}

func (u usage) empty() bool {
	return u.Input == 0 && u.Output == 0 && u.CacheRead == 0 && u.Thinking == 0 && u.Total == 0
}

func (u usage) transcript() transcript.Usage {
	return transcript.Usage{
		InputTokens:  u.Input + u.CacheRead,
		OutputTokens: u.Output,
		CachedTokens: u.CacheRead,
	}
}

type resultEvent struct {
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
	Response       string `json:"response"`
	Error          string `json:"error"`
	NumTurns       int    `json:"num_turns"`
	FinishedReason string `json:"finished_reason"`
	Usage          *usage `json:"usage"`
}

// Parse reads one stream-json line emitted by Antigravity CLI.
func (Adapter) Parse(s *adapter.Stream, raw []byte) error {
	var e envelope
	if err := json.Unmarshal(raw, &e); err != nil {
		return fmt.Errorf("agy: %w", err)
	}
	if e.Event == "" {
		return fmt.Errorf("agy: missing event type")
	}
	s.SetSession(e.ConversationID)
	switch e.Event {
	case "init":
		return nil
	case "step_update":
		if e.StepUpdate != nil {
			parseStep(s, *e.StepUpdate)
		}
	case "result":
		if e.Result != nil {
			parseResult(s, *e.Result)
		}
	}
	return nil
}

func parseStep(s *adapter.Stream, u stepUpdate) {
	s.SetSession(u.ConversationID)
	id := "step-" + strconv.Itoa(u.StepIndex)
	terminal := u.State != "" && u.State != stateActive
	if terminal && u.Usage != nil && !u.Usage.empty() && s.Mark("usage:"+id) {
		s.AddUsage(u.Usage.transcript())
	}
	switch u.StepType {
	case "agent_response":
		if u.TextDelta != "" {
			s.Append(transcript.RoleAssistant, u.TextDelta)
		}
		if terminal {
			s.Close()
		}
	case "tool":
		parseTool(s, id, u, terminal)
	}
}

func parseTool(s *adapter.Stream, id string, u stepUpdate, terminal bool) {
	name := u.ToolName
	var params json.RawMessage
	if u.ToolInfo != nil {
		if u.ToolInfo.Name != "" {
			name = u.ToolInfo.Name
		}
		params = u.ToolInfo.Parameters
	}
	if s.Mark("call:" + id) {
		s.Emit(transcript.Event{
			Kind:     transcript.KindToolCall,
			ToolID:   id,
			ToolName: name,
			Input:    adapter.JSON(params),
		})
	}
	if !terminal || !s.Mark("result:"+id) {
		return
	}
	isError := u.State != stateDone || (u.ToolInfo != nil && u.ToolInfo.Error != nil)
	s.Emit(transcript.Event{
		Kind:    transcript.KindToolResult,
		ToolID:  id,
		Text:    toolText(u, isError),
		IsError: isError,
	})
}

func toolText(u stepUpdate, isError bool) string {
	if info := u.ToolInfo; info != nil {
		if text := adapter.Text(info.Output); text != "" {
			return text
		}
		if text := toolErrorText(info.Error); text != "" {
			return text
		}
	}
	if isError {
		return strings.ToLower(u.State)
	}
	return ""
}

func toolErrorText(e *toolError) string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Type
}

func parseResult(s *adapter.Stream, r resultEvent) {
	s.SetSession(r.ConversationID)
	if s.HasResult() {
		return
	}
	s.Close()
	if u, ok := s.Usage(); ok {
		s.Emit(transcript.Event{Kind: transcript.KindUsage, Usage: &u})
	} else if r.NumTurns <= 1 && r.Usage != nil && !r.Usage.empty() {
		u := r.Usage.transcript()
		s.Emit(transcript.Event{Kind: transcript.KindUsage, Usage: &u})
	}
	if r.Status == statusSuccess {
		text := s.LastText()
		if text == "" {
			text = r.Response
		}
		s.Emit(transcript.Event{Kind: transcript.KindResult, Status: transcript.StatusSuccess, Text: text})
		return
	}
	text := failureText(r)
	s.Emit(transcript.Event{Kind: transcript.KindError, Text: text})
	s.Emit(transcript.Event{Kind: transcript.KindResult, Status: transcript.StatusError, Text: text})
}

func failureText(r resultEvent) string {
	switch {
	case r.Error != "":
		return r.Error
	case r.FinishedReason != "":
		return r.FinishedReason
	case r.Status != "":
		return strings.ToLower(r.Status)
	default:
		return "turn failed"
	}
}
