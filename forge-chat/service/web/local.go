package web

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/r59q/forge-tools/forge-chat/service/store"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
)

// LocalAgents serves the worker side of a paired connection. Its fixed destination
// and both bearer sources belong to the worker's local Agents deployment.
func LocalAgents(target *url.URL, shared, delegation forgeauth.Credentials) http.Handler {
	p := &AgentProxy{target: target, token: shared, Delegation: Delegation{Token: delegation}}
	mux := http.NewServeMux()
	patterns := append(agentPatterns(), setupPatterns()...)
	patterns = append(patterns, "GET /v1/host")
	for _, pattern := range patterns {
		mux.HandleFunc(pattern, p.local)
	}
	return servicekit.Secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Clean(r.URL.Path) != r.URL.Path || r.URL.RawPath != "" || r.Method == http.MethodHead {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

func (p *AgentProxy) local(w http.ResponseWriter, r *http.Request) {
	for _, name := range []string{"id", "request"} {
		if id := r.PathValue(name); id != "" && !store.ValidID(id) {
			http.NotFound(w, r)
			return
		}
	}
	if client := r.PathValue("client"); client != "" && !supportedClient(client) {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, clientsPath) && r.URL.RawQuery != "" &&
		(r.URL.Path != clientsPath || r.URL.RawQuery != "source=account") {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return
	}
	if isCLIPath(r.URL.Path) && r.URL.RawQuery != "" {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return
	}
	operator := r.Header.Get(operatorHeader) == "true"
	subject := r.Header.Get(subscriberID)
	out := agentRequest(r, operator, subject)
	forwardAgents(w, out, p.transport("", operator || subject != ""), publicResponse)
}
