package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const (
	selectMachinePath    = "/v1/chat-machines/select"
	maxSelectBodyBytes   = 64 << 10
	maxSelectPromptLen   = 16000
	maxSelectCustomLen   = 2000
	maxSelectCandidates  = 32
	selectTurnTimeout    = 45 * time.Second
	selectCleanupTimeout = 5 * time.Second
)

type selectMachineRequest struct {
	Prompt             string             `json:"prompt"`
	Repository         string             `json:"repository"`
	CustomInstructions string             `json:"customInstructions"`
	Candidates         []machineCandidate `json:"candidates"`
}

type machineCandidate struct {
	MachineID        string `json:"machineId"`
	Name             string `json:"name"`
	Client           string `json:"client"`
	CredentialSource string `json:"credentialSource"`
	Model            string `json:"model"`
}

type enrichedCandidate struct {
	machineCandidate
	specs *pb.MachineSpecs
}

type selectMachineResponse struct {
	MachineID string `json:"machineId"`
	Reason    string `json:"reason"`
}

func (p *AgentProxy) serveSelectMachine(w http.ResponseWriter, r *http.Request, browserToken forgeauth.Credentials) {
	w.Header().Set("Cache-Control", "no-store")
	subject, ok := p.authorizeSelectCaller(w, r, browserToken)
	if !ok {
		return
	}
	req, err := decodeSelectRequest(r)
	if err != nil {
		http.Error(w, "Invalid machine selection request", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), selectTurnTimeout)
	defer cancel()

	candidates := p.enrichCandidates(ctx, req.Candidates)
	if len(candidates) == 1 {
		writeSelectResponse(w, selectMachineResponse{
			MachineID: candidates[0].MachineID,
			Reason:    "Only eligible machine for this repository and model.",
		})
		return
	}

	router := pickRouterCandidate(candidates)
	if router.CredentialSource == sourceAccount && subject == "" {
		http.Error(w, "Subscriber credential required", http.StatusForbidden)
		return
	}
	prePrompt := buildMachineSelectPrompt(req, candidates)
	decision, err := p.runMachineSelectTurn(ctx, router, subject, prePrompt, candidates)
	if err != nil {
		dispatchError(w, r, err)
		return
	}
	writeSelectResponse(w, decision)
}

func (p *AgentProxy) authorizeSelectCaller(
	w http.ResponseWriter, r *http.Request, browserToken forgeauth.Credentials,
) (string, bool) {
	c := p.Delegation.identify(r, browserToken)
	switch c.kind {
	case callerChat:
		subject, valid := p.Delegation.subscriber(r.Context(), r.Header)
		if !valid {
			http.Error(w, "Subscriber credential required", http.StatusForbidden)
			return "", false
		}
		return subject, true
	case callerGatewayAdmin, callerGatewayMember:
		return c.userID, true
	default:
		http.Error(w, "Authentication required", http.StatusUnauthorized)
		return "", false
	}
}

func decodeSelectRequest(r *http.Request) (selectMachineRequest, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxSelectBodyBytes+1))
	if err != nil || len(body) > maxSelectBodyBytes {
		return selectMachineRequest{}, errors.New("request too large")
	}
	var req selectMachineRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return selectMachineRequest{}, err
	}
	req.Prompt = strings.TrimSpace(req.Prompt)
	req.Repository = sanitizeSpecText(req.Repository, 200)
	req.CustomInstructions = strings.TrimSpace(req.CustomInstructions)
	if req.Prompt == "" || len(req.Prompt) > maxSelectPromptLen || len(req.CustomInstructions) > maxSelectCustomLen {
		return selectMachineRequest{}, errors.New("invalid prompt")
	}
	if len(req.Candidates) == 0 || len(req.Candidates) > maxSelectCandidates {
		return selectMachineRequest{}, errors.New("invalid candidates")
	}
	seen := make(map[string]struct{}, len(req.Candidates))
	for i := range req.Candidates {
		if err := validateCandidate(&req.Candidates[i], seen); err != nil {
			return selectMachineRequest{}, err
		}
	}
	return req, nil
}

func validateCandidate(c *machineCandidate, seen map[string]struct{}) error {
	if !machines.ValidID(c.MachineID) {
		return errors.New("invalid machine id")
	}
	if _, dup := seen[c.MachineID]; dup {
		return errors.New("duplicate machine id")
	}
	seen[c.MachineID] = struct{}{}
	if !supportedClient(c.Client) || !slices.Contains([]string{sourceAccount, "saved", "environment"}, c.CredentialSource) {
		return errors.New("invalid client or credential source")
	}
	if c.Model != "" && !validModelToken(c.Model, 128) {
		return errors.New("invalid model")
	}
	c.Name = sanitizeSpecText(c.Name, 80)
	if c.Name == "" {
		c.Name = c.MachineID
	}
	return nil
}

func (p *AgentProxy) enrichCandidates(ctx context.Context, raw []machineCandidate) []enrichedCandidate {
	out := make([]enrichedCandidate, len(raw))
	var wg sync.WaitGroup
	for i, c := range raw {
		out[i].machineCandidate = c
		wg.Go(func() {
			out[i].specs = p.HostSpecs(ctx, c.MachineID)
		})
	}
	wg.Wait()
	return out
}

func credentialRank(source string) int {
	switch source {
	case sourceAccount:
		return 0
	case "saved":
		return 1
	default:
		return 2
	}
}

// pickRouterCandidate prefers subscription-backed candidates over API keys,
// breaking ties in favor of the built-in server for lowest latency.
func pickRouterCandidate(candidates []enrichedCandidate) enrichedCandidate {
	best := candidates[0]
	for _, c := range candidates[1:] {
		bestRank, curRank := credentialRank(best.CredentialSource), credentialRank(c.CredentialSource)
		if curRank < bestRank || (curRank == bestRank && c.MachineID == machines.DefaultID && best.MachineID != machines.DefaultID) {
			best = c
		}
	}
	return best
}

func writeSelectResponse(w http.ResponseWriter, resp selectMachineResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
