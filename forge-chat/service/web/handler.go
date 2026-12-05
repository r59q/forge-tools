package web

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/servicekit"
)

// Handler serves the public HTML shell and assets alongside authenticated API routes.
func Handler(assets fs.FS, api http.Handler, agents *AgentProxy, token forgeauth.Credentials) http.Handler {
	routes := http.NewServeMux()
	files := http.FileServerFS(assets)
	routes.Handle("GET /v1/chat-metadata", authorize(token, api))
	routes.Handle("PATCH /v1/chat-metadata/{id}", authorize(token, api))
	agents.routes(routes, token)
	agents.setupRoutes(routes, token)
	agents.Delegation.inviteRoutes(routes, token)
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

// Dispatch machine paths before ServeMux can redirect a noncanonical URL and
// echo its query. Only the generated machine routes handle these namespaces.
func machineRoutes(api, other http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean(r.URL.Path)
		if !machinePath(r.URL.Path) && !machinePath(clean) {
			other.ServeHTTP(w, r)
			return
		}
		if r.URL.RawPath != "" || clean != r.URL.Path {
			http.NotFound(w, r)
			return
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery || r.Header.Get("X-HTTP-Method-Override") != "" {
			http.Error(w, "Invalid machine request", http.StatusBadRequest)
			return
		}
		api.ServeHTTP(w, r)
	})
}

func machinePath(p string) bool {
	return strings.HasPrefix(p, "/v1/machines") || strings.HasPrefix(p, "/v1/machine-enrollments")
}
