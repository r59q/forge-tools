package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
)

func buildMachineSelectPrompt(req selectMachineRequest, candidates []enrichedCandidate) string {
	var b strings.Builder
	b.WriteString("You are selecting the single best machine to run a coding-agent session.\n")
	b.WriteString("Do NOT run tools, inspect files, or execute commands.\n")
	b.WriteString("Rules:\n")
	b.WriteString("1. Choose a machine whose hardware (CPU cores, available RAM, GPU) best matches the task.\n")
	b.WriteString("2. When multiple machines are equally suitable, prefer a machine using a subscription over an API key.\n")
	if req.CustomInstructions != "" {
		b.WriteString("\nUser routing instructions:\n")
		b.WriteString(req.CustomInstructions)
		b.WriteString("\n")
	}
	b.WriteString("\nAvailable machines:\n")
	for _, c := range candidates {
		billing := "API key"
		if c.CredentialSource == sourceAccount {
			billing = "subscription"
		}
		fmt.Fprintf(&b, "- machineId: %s | name: %s | specs: %s | billing: %s\n",
			c.MachineID, c.Name, describeSpecs(c.specs), billing)
	}
	if req.Repository != "" {
		fmt.Fprintf(&b, "\nRepository: %s\n", req.Repository)
	}
	b.WriteString("\nTask prompt:\n")
	b.WriteString(req.Prompt)
	b.WriteString("\n\nRespond ONLY with valid JSON on one line: ")
	b.WriteString(`{"machineId":"<exact machineId from list>","reason":"<one short sentence explaining the choice>"}`)
	return b.String()
}

func describeSpecs(s *pb.MachineSpecs) string {
	if s == nil {
		return "unknown"
	}
	parts := make([]string, 0, 3)
	if s.CpuCores > 0 {
		parts = append(parts, fmt.Sprintf("%d CPU cores", s.CpuCores))
	}
	if s.RamAvailableBytes > 0 && s.RamBytes > 0 {
		parts = append(parts, fmt.Sprintf("%s RAM available of %s total", formatByteSize(s.RamAvailableBytes), formatByteSize(s.RamBytes)))
	} else if s.RamBytes > 0 {
		parts = append(parts, fmt.Sprintf("%s RAM total", formatByteSize(s.RamBytes)))
	}
	switch {
	case s.GpuAvailable && s.GpuName != "":
		parts = append(parts, "GPU available ("+s.GpuName+")")
	case s.GpuAvailable:
		parts = append(parts, "GPU available")
	default:
		parts = append(parts, "No GPU")
	}
	return strings.Join(parts, ", ")
}

func formatByteSize(n int64) string {
	const (
		mib = 1 << 20
		gib = 1 << 30
	)
	if n >= gib {
		return fmt.Sprintf("%.1f GiB", float64(n)/float64(gib))
	}
	return fmt.Sprintf("%d MiB", max(int64(1), n/mib))
}

func (p *AgentProxy) runMachineSelectTurn(
	ctx context.Context,
	router enrichedCandidate,
	subject, prePrompt string,
	candidates []enrichedCandidate,
) (selectMachineResponse, error) {
	delegated := router.CredentialSource == sourceAccount || (subject != "" && p.Delegation.Token != nil)
	transport := p.transport(router.MachineID, delegated)
	reqSubject := subject
	if !delegated && (router.MachineID == "" || router.MachineID == machines.DefaultID) {
		reqSubject = ""
	}

	agentID, err := createScratchRouterAgent(ctx, transport, router, reqSubject)
	if err != nil {
		return selectMachineResponse{}, err
	}
	defer p.cleanupScratchRouterAgent(ctx, transport, router.MachineID, agentID, reqSubject)

	if err := sendRouterPrompt(ctx, transport, agentID, reqSubject, prePrompt); err != nil {
		return selectMachineResponse{}, err
	}
	replyText, err := readRouterReply(ctx, transport, agentID, reqSubject)
	if err != nil {
		return selectMachineResponse{}, err
	}
	return parseMachineDecision(replyText, candidates), nil
}

func newInternalAgentRequest(ctx context.Context, method, path, subject string, body []byte) *http.Request {
	headers := http.Header{"Accept": {"application/json"}}
	var reader io.Reader
	if body != nil {
		headers.Set("Content-Type", "application/json")
		reader = bytes.NewReader(body)
	}
	if subject != "" {
		headers.Set(subscriberID, subject)
	}
	return (&http.Request{
		Method:        method,
		URL:           &url.URL{Path: path},
		Header:        headers,
		Body:          io.NopCloser(readerOrEmpty(reader)),
		ContentLength: int64(len(body)),
	}).WithContext(ctx)
}

func readerOrEmpty(r io.Reader) io.Reader {
	if r != nil {
		return r
	}
	return http.NoBody
}

func createScratchRouterAgent(
	ctx context.Context, transport http.RoundTripper, router enrichedCandidate, subject string,
) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"client":           router.Client,
		"model":            router.Model,
		"credentialSource": router.CredentialSource,
		"workspace":        map[string]any{"kind": "scratch"},
		"policy":           map[string]any{"mode": "read_only", "ask": false},
		"limits":           map[string]any{"turnTimeout": "40s"},
	})
	if err != nil {
		return "", err
	}
	resp, err := transport.RoundTrip(newInternalAgentRequest(ctx, http.MethodPost, "/v1/agents", subject, payload))
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("could not start machine selection turn")
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&created); err != nil || created.ID == "" {
		return "", errors.New("invalid routing agent response")
	}
	return created.ID, nil
}

func sendRouterPrompt(ctx context.Context, transport http.RoundTripper, agentID, subject, prompt string) error {
	payload, err := json.Marshal(map[string]string{"text": prompt})
	if err != nil {
		return err
	}
	req := newInternalAgentRequest(ctx, http.MethodPost, "/v1/agents/"+agentID+"/messages", subject, payload)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return errors.New("could not send machine selection prompt")
	}
	return nil
}

func readRouterReply(ctx context.Context, transport http.RoundTripper, agentID, subject string) (string, error) {
	req := newInternalAgentRequest(ctx, http.MethodGet, "/v1/agents/"+agentID+"/stream", subject, nil)
	req.URL.RawQuery = "after=0"
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("could not stream machine selection result")
	}
	return scanRouterStream(resp.Body)
}

func scanRouterStream(r io.Reader) (string, error) {
	scanner := bufio.NewScanner(io.LimitReader(r, 512<<10))
	scanner.Buffer(make([]byte, 0, 16<<10), 256<<10)
	var lastAssistant string
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var env struct {
			Event struct {
				Kind   string `json:"kind"`
				Role   string `json:"role"`
				Text   string `json:"text"`
				Status string `json:"status"`
			} `json:"event"`
		}
		if json.Unmarshal(line, &env) != nil {
			continue
		}
		if env.Event.Kind == "message" && env.Event.Role == "assistant" && strings.TrimSpace(env.Event.Text) != "" {
			lastAssistant = env.Event.Text
		}
		if env.Event.Kind == "result" {
			if strings.TrimSpace(env.Event.Text) != "" {
				return env.Event.Text, nil
			}
			return lastAssistant, nil
		}
	}
	return lastAssistant, scanner.Err()
}

func (p *AgentProxy) cleanupScratchRouterAgent(
	parent context.Context, transport http.RoundTripper, machineID, agentID, subject string,
) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), selectCleanupTimeout)
	defer cancel()
	if machineID == "" || machineID == machines.DefaultID {
		req := newInternalAgentRequest(ctx, http.MethodDelete, "/v1/agents/"+agentID, subject, nil)
		if resp, err := transport.RoundTrip(req); err == nil {
			_ = resp.Body.Close()
		}
		return
	}
	req := newInternalAgentRequest(ctx, http.MethodPost, "/v1/agents/"+agentID+"/stop", subject, nil)
	if resp, err := transport.RoundTrip(req); err == nil {
		_ = resp.Body.Close()
	}
	if p.ArchiveAgent != nil {
		p.ArchiveAgent(ctx, machineID, agentID)
	}
}

func parseMachineDecision(reply string, candidates []enrichedCandidate) selectMachineResponse {
	allowed := make(map[string]enrichedCandidate, len(candidates))
	for _, c := range candidates {
		allowed[c.MachineID] = c
	}
	if decision, ok := extractDecisionJSON(reply, allowed); ok {
		return decision
	}
	for _, c := range candidates {
		if strings.Contains(reply, c.MachineID) {
			return selectMachineResponse{
				MachineID: c.MachineID,
				Reason:    "Selected " + c.Name + " based on task and machine specs.",
			}
		}
	}
	fallback := pickRouterCandidate(candidates)
	return selectMachineResponse{
		MachineID: fallback.MachineID,
		Reason:    "Auto-select defaulted to " + fallback.Name + " (routing response could not be parsed).",
	}
}

func extractDecisionJSON(reply string, allowed map[string]enrichedCandidate) (selectMachineResponse, bool) {
	start := strings.IndexByte(reply, '{')
	end := strings.LastIndexByte(reply, '}')
	if start < 0 || end <= start {
		return selectMachineResponse{}, false
	}
	var parsed struct {
		MachineID string `json:"machineId"`
		Reason    string `json:"reason"`
	}
	if json.Unmarshal([]byte(reply[start:end+1]), &parsed) != nil {
		return selectMachineResponse{}, false
	}
	chosen, ok := allowed[strings.TrimSpace(parsed.MachineID)]
	if !ok {
		return selectMachineResponse{}, false
	}
	reason := sanitizeSpecText(parsed.Reason, 240)
	if reason == "" {
		reason = "Selected " + chosen.Name + " based on task and machine specs."
	}
	return selectMachineResponse{MachineID: chosen.MachineID, Reason: reason}, true
}
