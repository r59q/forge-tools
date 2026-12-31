package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const (
	clientsPath   = "/v1/clients"
	sourceAccount = "account"
)

func supportedClient(client string) bool {
	return client == "agy" || client == "codex" || client == "claude" || client == "gemini"
}

func setupPatterns() []string {
	return []string{
		"GET /v1/clients", "POST /v1/clients/{client}/key/verify", "PUT /v1/clients/{client}/key",
		"DELETE /v1/clients/{client}/key", "PUT /v1/clients/{client}/source", "POST /v1/clients/{client}/sign-in/start",
		"POST /v1/clients/{client}/sign-in/complete",
		"GET /v1/clients/{client}/sign-in", "POST /v1/clients/{client}/sign-in/cancel", "POST /v1/clients/{client}/sign-in/sign-out",
		"GET /v1/cli", "POST /v1/cli/{client}/update", "DELETE /v1/cli/{client}",
	}
}

func (p *AgentProxy) setupRoutes(mux *http.ServeMux, chat forgeauth.Credentials) {
	for _, pattern := range setupPatterns() {
		agentRoute(mux, pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p.setup(w, r, chat) }))
	}
}

func (p *AgentProxy) setup(w http.ResponseWriter, r *http.Request, chat forgeauth.Credentials) {
	w.Header().Set("Cache-Control", "no-store")
	list := r.URL.Path == clientsPath
	noClientParam := list || r.URL.Path == cliPath
	if r.Method == http.MethodHead || r.URL.RawPath != "" || (!noClientParam && !supportedClient(r.PathValue("client"))) {
		http.NotFound(w, r)
		return
	}
	account := list && r.URL.RawQuery == "source=account"
	if r.URL.RawQuery != "" && !account {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return
	}
	needsSubscriber := account || strings.Contains(r.URL.Path, "/sign-in")
	c := p.Delegation.identify(r, chat)
	switch c.kind {
	case callerChat:
		if !list {
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		p.serve(w, r, access{setup: true, needsSubscriber: needsSubscriber})
	case callerOperator:
		p.serve(w, r, access{setup: true, operator: true, needsSubscriber: needsSubscriber})
	case callerGatewayAdmin:
		p.serve(w, r, access{
			setup: true, operator: true, needsSubscriber: needsSubscriber,
			subject: c.userID, subjectVerified: true,
		})
	case callerGatewayMember:
		if !list {
			http.Error(w, "Operator access required", http.StatusForbidden)
			return
		}
		p.serve(w, r, access{
			setup: true, needsSubscriber: needsSubscriber,
			subject: c.userID, subjectVerified: true,
		})
	default:
		http.Error(w, "Authentication required", http.StatusUnauthorized)
	}
}

// Project the typed setup response before writing browser headers. Only the provider
// can populate instruction, and only the authorized native flow may receive it.
func setupResponse(path string, r *http.Response) ([]byte, error) {
	const limit = 256 << 10
	if path != clientsPath && !strings.Contains(path, "/sign-in") && !isCLIPath(path) {
		return []byte("{}"), nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || len(data) > limit {
		return nil, errors.New("invalid setup response")
	}
	if path == cliPath {
		listing, err := decodeCLIListing(data)
		if err != nil {
			return nil, err
		}
		return json.Marshal(listing)
	}
	if isCLIPath(path) {
		item, err := decodeCLIItem(data)
		if err != nil {
			return nil, err
		}
		return json.Marshal(item)
	}
	if path == clientsPath {
		var listing struct {
			Clients []clientStatus `json:"clients"`
		}
		if err := json.Unmarshal(data, &listing); err != nil || listing.Clients == nil {
			return nil, errors.New("invalid client listing")
		}
		for _, client := range listing.Clients {
			if !client.valid() {
				return nil, errors.New("invalid client status")
			}
		}
		return json.Marshal(listing)
	}
	var progress struct {
		Phase        string `json:"phase"`
		Instruction  string `json:"instruction,omitempty"`
		AcceptsInput bool   `json:"acceptsInput,omitempty"`
	}
	phases := []string{"pending", "completed", "cancelled", "expired", "denied"}
	if json.Unmarshal(data, &progress) != nil || !slices.Contains(phases, progress.Phase) {
		return nil, errors.New("invalid sign-in progress")
	}
	if progress.Phase != "pending" {
		progress.Instruction = ""
		progress.AcceptsInput = false
	}
	return json.Marshal(progress)
}

type clientModel struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"displayName,omitempty"`
	Description   string   `json:"description,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
}

func (m clientModel) valid() bool {
	if !validModelToken(m.ID, 128) || len(m.DisplayName) > 160 || len(m.Description) > 400 || len(m.Efforts) > 16 {
		return false
	}
	if hasControlChar(m.DisplayName) || hasControlChar(m.Description) {
		return false
	}
	for _, effort := range m.Efforts {
		if !validModelToken(effort, 32) {
			return false
		}
	}
	return m.DefaultEffort == "" || slices.Contains(m.Efforts, m.DefaultEffort)
}

func validModelToken(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen || strings.HasPrefix(s, "-") {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f })
}

func hasControlChar(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

type clientStatus struct {
	Client        string         `json:"client"`
	Source        string         `json:"source"`
	State         string         `json:"state"`
	DeploymentKey bool           `json:"deploymentKey"`
	CanSaveKey    bool           `json:"canSaveKey"`
	CanSignIn     bool           `json:"canSignIn"`
	Models        *[]clientModel `json:"models,omitempty"`
}

func (s clientStatus) valid() bool {
	var models []clientModel
	if s.Models != nil {
		models = *s.Models
	}
	if !supportedClient(s.Client) || !slices.Contains([]string{"", "environment", "saved", sourceAccount}, s.Source) ||
		!slices.Contains([]string{"ready", "needs_attention", "needs_setup"}, s.State) || len(models) > 200 {
		return false
	}
	for _, m := range models {
		if !m.valid() {
			return false
		}
	}
	return true
}

// Setup replies are small unary messages. Read the final response directly so only
// the projected JSON reaches the caller, including when Agents sends headers early.
func forwardSetup(w http.ResponseWriter, out *http.Request, transport http.RoundTripper) {
	path := out.URL.Path
	// Only key verification, key storage, shared-source selection and sign-in completion take browser data.
	if out.Method != http.MethodPut && !strings.HasSuffix(path, "/key/verify") && !strings.HasSuffix(path, "/sign-in/complete") {
		out.Body = nil
		out.ContentLength = 0
		out.TransferEncoding = nil
	}
	reply, err := transport.RoundTrip(out)
	if err != nil {
		dispatchError(w, out, err)
		return
	}
	defer func() { _ = reply.Body.Close() }()
	if reply.StatusCode < 200 || reply.StatusCode >= 300 && reply.StatusCode < 400 || reply.StatusCode == http.StatusUnauthorized {
		http.Error(w, "Unexpected setup response", http.StatusBadGateway)
		return
	}
	if reply.StatusCode >= 400 {
		w.WriteHeader(reply.StatusCode)
		return
	}
	data, err := setupResponse(path, reply)
	if err != nil {
		http.Error(w, "Invalid setup response", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.StatusCode)
	_, _ = w.Write(data)
}
