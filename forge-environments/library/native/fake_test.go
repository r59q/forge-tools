package native

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

// fakeGitHub is an in-memory GitHub environments API for one repository.
type fakeGitHub struct {
	t    *testing.T
	repo string

	mu       sync.Mutex
	envs     map[string]string
	requests []string
}

func newFakeGitHub(t *testing.T, repo string) *fakeGitHub {
	t.Helper()

	return &fakeGitHub{t: t, repo: repo, envs: map[string]string{}}
}

// calls returns "METHOD escaped-path" for each request so far.
func (f *fakeGitHub) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.requests...)
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	path := r.URL.EscapedPath()
	f.requests = append(f.requests, r.Method+" "+path)

	list := "/repos/" + f.repo + "/environments"
	switch {
	case path == list && r.Method == http.MethodGet:
		f.list(w)
	case strings.HasPrefix(path, list+"/"):
		f.one(w, r, strings.TrimPrefix(path, list+"/"))
	default:
		f.t.Errorf("unexpected %s %s", r.Method, path)
		http.NotFound(w, r)
	}
}

func (f *fakeGitHub) list(w http.ResponseWriter) {
	items := []json.RawMessage{}
	for key := range f.envs {
		items = append(items, f.body(key))
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(items), "environments": items})
}

func (f *fakeGitHub) one(w http.ResponseWriter, r *http.Request, escaped string) {
	name, err := url.PathUnescape(escaped)
	if err != nil || strings.Contains(escaped, "/") {
		f.t.Errorf("unescaped name %q", escaped)
	}

	key := strings.ToLower(name)
	_, found := f.envs[key]
	switch {
	case r.Method == http.MethodPut:
		if !found {
			f.envs[key] = name
		}

		_, _ = w.Write(f.body(key))
	case !found:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	case r.Method == http.MethodGet:
		_, _ = w.Write(f.body(key))
	case r.Method == http.MethodDelete:
		delete(f.envs, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		f.t.Errorf("unexpected method %s", r.Method)
	}
}

func (f *fakeGitHub) body(key string) json.RawMessage {
	data, _ := json.Marshal(map[string]any{
		"id":         len(key),
		"name":       f.envs[key],
		"html_url":   "https://github.com/" + f.repo + "/deployments/activity_log?environments_filter=" + f.envs[key],
		"created_at": "2026-01-02T03:04:05Z",
		"updated_at": "2026-01-02T03:04:05Z",
	})

	return data
}

// serve starts h and returns a source for it.
func serve(t *testing.T, id string, kind forgeauth.Kind, h http.Handler) Source {
	t.Helper()

	s := httptest.NewServer(h)
	t.Cleanup(s.Close)

	return Source{ID: id, Session: &forgeauth.Session{Kind: kind, BaseURL: s.URL, Client: s.Client()}}
}

// testClient returns a client with one source named "source".
func testClient(t *testing.T, kind forgeauth.Kind, h http.Handler) *Client {
	t.Helper()

	c, err := New(serve(t, "source", kind, h))
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// refuse fails the test on any request.
func refuse(t *testing.T) http.HandlerFunc {
	t.Helper()

	return func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}
