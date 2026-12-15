package daytona

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

const (
	// maxStdinBytes keeps shell-encoded stdin well below POSIX argument limits.
	maxStdinBytes           = 32 << 10
	sessionCleanupTimeout   = 5 * time.Second
	foregroundSessionPrefix = "forge-work-"
	serviceSessionPrefix    = "forge-svc-"
)

// SessionExecuteRequest is the body of a Daytona toolbox session exec call.
type SessionExecuteRequest struct {
	Command  string `json:"command"`
	RunAsync bool   `json:"runAsync,omitempty"`
}

// SessionExecuteResponse is the response from a Daytona toolbox session exec call.
type SessionExecuteResponse struct {
	CmdID    string `json:"cmdId"`
	ExitCode *int   `json:"exitCode"`
	Output   string `json:"output"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// RunWorkload stages optional files and executes a command remotely inside the
// Daytona sandbox identified by handle. It never runs commands on the broker
// host and never passes provider credentials to the workload.
//
// When in.Background is true, the command starts asynchronously in a persistent
// Daytona session that stays running after RunWorkload returns. Otherwise, an
// ephemeral session is deleted when the command finishes or is interrupted.
func (p *Provider) RunWorkload(ctx context.Context, handle string, in environments.WorkloadInput) (environments.WorkloadResult, error) {
	if err := p.validateWorkload(in); err != nil {
		return environments.WorkloadResult{}, err
	}

	sb, err := p.Resolve(ctx, handle)
	if err != nil {
		return environments.WorkloadResult{}, err
	}
	if err = p.stageFiles(ctx, sb, in.WorkDir, in.Files); err != nil {
		return environments.WorkloadResult{}, err
	}

	sessionID := newSessionID(in.Background)
	if err = p.client.CreateSession(ctx, sb, sessionID); err != nil {
		return environments.WorkloadResult{}, fmt.Errorf("daytona: create session: %w", err)
	}

	cmd := buildShellCommand(in)
	if in.Background {
		return p.startService(ctx, sb, sessionID, cmd)
	}

	return p.runForeground(ctx, sb, sessionID, cmd)
}

func (p *Provider) validateWorkload(in environments.WorkloadInput) error {
	if len(in.Command) == 0 || in.Command[0] == "" {
		return fmt.Errorf("%w: command is required", environments.ErrInvalid)
	}
	if len(in.Stdin) > maxStdinBytes {
		return fmt.Errorf("%w: daytona stdin exceeds %d bytes", environments.ErrInvalid, maxStdinBytes)
	}
	if containsSecret(in, p.client.cfg.apiKey) {
		return fmt.Errorf("%w: workload input must not contain provider credentials", environments.ErrInvalid)
	}

	return nil
}

func (p *Provider) stageFiles(ctx context.Context, sb Sandbox, workDir string, files map[string][]byte) error {
	if len(files) == 0 {
		return nil
	}

	paths := make([]string, 0, len(files))
	for rel := range files {
		paths = append(paths, rel)
	}
	sort.Strings(paths)

	for _, rel := range paths {
		dest := stagePath(workDir, rel)
		if err := p.client.UploadFile(ctx, sb, dest, files[rel]); err != nil {
			return fmt.Errorf("daytona: stage file %q: %w", rel, err)
		}
	}

	return nil
}

func (p *Provider) startService(ctx context.Context, sb Sandbox, sessionID, cmd string) (environments.WorkloadResult, error) {
	startedAt := p.now()
	resp, err := p.client.ExecuteSession(ctx, sb, sessionID, SessionExecuteRequest{
		Command:  cmd,
		RunAsync: true,
	})
	if err != nil {
		p.cleanupSession(ctx, sb, sessionID)
		return environments.WorkloadResult{}, fmt.Errorf("daytona: start service: %w", err)
	}

	return environments.WorkloadResult{
		Background: true,
		ProcessID:  p.processID(sessionID, resp.CmdID),
		StartedAt:  startedAt,
	}, nil
}

func (p *Provider) runForeground(ctx context.Context, sb Sandbox, sessionID, cmd string) (environments.WorkloadResult, error) {
	defer p.cleanupSession(ctx, sb, sessionID)

	startedAt := p.now()
	resp, err := p.client.ExecuteSession(ctx, sb, sessionID, SessionExecuteRequest{
		Command: cmd,
	})
	if err != nil {
		return environments.WorkloadResult{}, fmt.Errorf("daytona: run workload: %w", err)
	}
	if resp.ExitCode == nil {
		return environments.WorkloadResult{}, fmt.Errorf("%w: daytona session exec returned no exit code", environments.ErrProvider)
	}

	rawOut, rawErr := sessionStreams(resp)
	stdout, stdoutTrunc := p.sanitizeOutput(rawOut)
	stderr, stderrTrunc := p.sanitizeOutput(rawErr)

	return environments.WorkloadResult{
		ExitCode:        *resp.ExitCode,
		Stdout:          stdout,
		Stderr:          stderr,
		StdoutTruncated: stdoutTrunc,
		StderrTruncated: stderrTrunc,
		StartedAt:       startedAt,
		FinishedAt:      p.now(),
	}, nil
}

func (p *Provider) cleanupSession(ctx context.Context, sb Sandbox, sessionID string) {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionCleanupTimeout)
	defer cancel()

	_ = p.client.DeleteSession(cleanCtx, sb, sessionID)
}

func (p *Provider) processID(sessionID, cmdID string) string {
	cmdID = strings.TrimSpace(p.client.redact(cmdID))
	if cmdID == "" {
		return sessionID
	}

	return sessionID + "/" + cmdID
}

// sanitizeOutput replaces invalid UTF-8, redacts the API key before truncation
// so no partial secret can remain at the boundary, and caps output at 1 MiB.
func (p *Provider) sanitizeOutput(s string) ([]byte, bool) {
	if s == "" {
		return nil, false
	}

	clean := p.client.redact(strings.ToValidUTF8(s, "\ufffd"))
	if len(clean) <= environments.MaxWorkloadOutputBytes {
		return []byte(clean), false
	}

	cut := environments.MaxWorkloadOutputBytes
	for cut > 0 && !utf8.RuneStart(clean[cut]) {
		cut--
	}

	return []byte(clean[:cut]), true
}

func sessionStreams(resp SessionExecuteResponse) (string, string) {
	if resp.Stdout == "" && resp.Stderr == "" && resp.Output != "" {
		return resp.Output, ""
	}

	return resp.Stdout, resp.Stderr
}

func stagePath(workDir, relPath string) string {
	if workDir == "" {
		return relPath
	}

	return path.Join(workDir, relPath)
}

func newSessionID(background bool) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}

	prefix := foregroundSessionPrefix
	if background {
		prefix = serviceSessionPrefix
	}

	return prefix + hex.EncodeToString(b[:])
}

func containsSecret(in environments.WorkloadInput, secret string) bool {
	if secret == "" {
		return false
	}
	if strings.Contains(in.WorkDir, secret) || bytes.Contains(in.Stdin, []byte(secret)) {
		return true
	}
	for _, arg := range in.Command {
		if strings.Contains(arg, secret) {
			return true
		}
	}
	for k, v := range in.Env {
		if strings.Contains(k, secret) || strings.Contains(v, secret) {
			return true
		}
	}
	for name, content := range in.Files {
		if strings.Contains(name, secret) || bytes.Contains(content, []byte(secret)) {
			return true
		}
	}

	return false
}

// buildShellCommand converts argv, WorkDir, Env and Stdin into a POSIX sh
// command with single-quoted arguments so no shell expansion occurs.
func buildShellCommand(in environments.WorkloadInput) string {
	var parts []string
	if len(in.Env) > 0 {
		parts = append(parts, "env")
		keys := make([]string, 0, len(in.Env))
		for k := range in.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, shellQuote(k+"="+in.Env[k]))
		}
	}
	for _, arg := range in.Command {
		parts = append(parts, shellQuote(arg))
	}

	cmd := strings.Join(parts, " ")
	if len(in.Stdin) > 0 {
		cmd = stdinCommand(in.Stdin) + " | " + cmd
	}
	if in.WorkDir != "" {
		cmd = "cd " + shellQuote(in.WorkDir) + " && " + cmd
	}

	return cmd
}

func stdinCommand(data []byte) string {
	if !bytes.Contains(data, []byte{0}) && utf8.Valid(data) {
		return "printf '%s' " + shellQuote(string(data))
	}

	var b strings.Builder
	b.WriteString("printf '")
	for _, ch := range data {
		if ch >= 0x20 && ch <= 0x7e && ch != '\'' && ch != '\\' && ch != '%' {
			b.WriteByte(ch)
			continue
		}
		fmt.Fprintf(&b, "\\%03o", ch)
	}
	b.WriteByte('\'')

	return b.String()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
