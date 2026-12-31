package web

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
)

// Handler serves the public HTML shell and assets alongside authenticated API routes.
func Handler(assets fs.FS, api http.Handler, agents *AgentProxy, token forgeauth.Credentials) http.Handler {
	routes := http.NewServeMux()
	files := http.FileServerFS(assets)
	metadata := agents.Delegation.authorizeChat(token, api)
	for _, scope := range []string{"/v1", chatMachines + "/{machine}"} {
		routes.Handle("GET "+scope+"/chat-metadata", metadata)
		routes.Handle("PATCH "+scope+"/chat-metadata/{id}", metadata)
	}
	routes.Handle("GET "+chatMachines, api)
	routes.HandleFunc("POST "+selectMachinePath, func(w http.ResponseWriter, r *http.Request) {
		agents.serveSelectMachine(w, r, token)
	})
	routes.Handle("GET /v1/repositories", agents.Delegation.authorizeChat(token, http.HandlerFunc(agents.serveRepositories)))
	agents.routes(routes, token)
	agents.setupRoutes(routes, token)
	agents.Delegation.subscriberRoutes(routes, token)
	routes.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		asset(w, r, assets, files, "index.html")
	})
	for _, dir := range []string{"app", "src"} {
		routes.HandleFunc("GET /"+dir+"/{file}", func(w http.ResponseWriter, r *http.Request) {
			asset(w, r, assets, files, dir+"/"+r.PathValue("file"))
		})
	}
	return servicekit.Secure(http.NewCrossOriginProtection().Handler(machineRoutes(api, routes)))
}

func asset(w http.ResponseWriter, r *http.Request, assets fs.FS, files http.Handler, name string) {
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'")
	info, err := fs.Stat(assets, name)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	files.ServeHTTP(w, r)
}

// Check machine paths before ServeMux can redirect a noncanonical URL and echo its query.
func machineRoutes(api, other http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean(r.URL.Path)
		chat := strings.HasPrefix(clean, chatMachines) || strings.HasPrefix(r.URL.Path, chatMachines)
		if !chat && !machinePath(r.URL.Path) && !machinePath(clean) {
			if clean != r.URL.Path && subscriberPath(clean) {
				http.NotFound(w, r)
				return
			}
			other.ServeHTTP(w, r)
			return
		}
		if r.URL.RawPath != "" || clean != r.URL.Path || chat && r.Method == http.MethodHead {
			http.NotFound(w, r)
			return
		}
		queryForbidden := !chat || clean == chatMachines || clean == selectMachinePath
		hasQuery := r.URL.RawQuery != "" || r.URL.ForceQuery
		if queryForbidden && hasQuery || r.Header.Get("X-HTTP-Method-Override") != "" {
			http.Error(w, "Invalid machine request", http.StatusBadRequest)
			return
		}
		if chat {
			other.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
}

func machinePath(p string) bool {
	return strings.HasPrefix(p, "/v1/machines") || strings.HasPrefix(p, "/v1/machine-enrollments")
}

func subscriberPath(p string) bool {
	return p == "/v1/subscribers" || strings.HasPrefix(p, "/v1/subscriber-invites")
}

const chatMachines = "/v1/chat-machines"

// Register the same operation and policy for legacy and machine-qualified calls.
func agentRoute(mux *http.ServeMux, pattern string, handler http.Handler) {
	mux.Handle(pattern, handler)
	method, suffix, _ := strings.Cut(pattern, " /v1")
	mux.HandleFunc(method+" "+chatMachines+"/{machine}"+suffix, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("machine")
		if !machines.ValidID(id) {
			http.NotFound(w, r)
			return
		}
		out := r.Clone(r.Context())
		out.URL.Path = "/v1" + strings.TrimPrefix(out.URL.Path, chatMachines+"/"+id)
		handler.ServeHTTP(w, out)
	})
}
