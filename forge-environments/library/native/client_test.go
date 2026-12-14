package native

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgehttp"
)

var repo = RepositoryRef{Source: "source", Repository: "o/r"}

func TestGitHubLifecycle(t *testing.T) {
	f := newFakeGitHub(t, "o/r")
	c := testClient(t, forgeauth.GitHub, f)
	ref := Ref{RepositoryRef: repo, Name: "prod/eu 1"}
	path := "/repos/o/r/environments/prod%2Feu%201"

	e, err := c.Create(t.Context(), ref)
	if err != nil || e.Ref != ref || e.ID == "" || e.URL == "" || e.CreatedAt.IsZero() {
		t.Fatalf("create %+v %v", e, err)
	}

	want := []string{"GET " + path, "PUT " + path}
	if got := f.calls(); !slices.Equal(got, want) {
		t.Fatalf("create calls %v, want %v", got, want)
	}

	if e, err = c.Get(t.Context(), Ref{RepositoryRef: repo, Name: "PROD/EU 1"}); err != nil || e.Name != "prod/eu 1" {
		t.Fatalf("case-insensitive get %+v %v", e, err)
	}

	list, err := c.List(t.Context(), repo)
	if err != nil || len(list) != 1 || list[0].Ref != ref {
		t.Fatalf("list %+v %v", list, err)
	}

	if err := c.Delete(t.Context(), ref); err != nil {
		t.Fatal(err)
	}

	if got := f.calls(); got[len(got)-1] != "DELETE "+path {
		t.Fatalf("delete calls %v", got)
	}

	if _, err := c.Get(t.Context(), ref); !errors.Is(err, ErrNotFound) || !errors.Is(err, forgehttp.ErrNotFound) {
		t.Fatalf("deleted get %v", err)
	}
	if err := c.Delete(t.Context(), ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing delete %v", err)
	}
}

func TestCreateExisting(t *testing.T) {
	f := newFakeGitHub(t, "o/r")
	f.envs["prod"] = "Prod"
	c := testClient(t, forgeauth.GitHub, f)

	if _, err := c.Create(t.Context(), Ref{RepositoryRef: repo, Name: "prod"}); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate create %v", err)
	}

	if got := f.calls(); len(got) != 1 || !strings.HasPrefix(got[0], "GET ") {
		t.Fatalf("existing environment changed: %v", got)
	}
}

func TestSourceIsolation(t *testing.T) {
	a := newFakeGitHub(t, "o/r")
	b := newFakeGitHub(t, "o/r")
	c, err := New(serve(t, "a", forgeauth.GitHub, a), serve(t, "b", forgeauth.GitHub, b))
	if err != nil {
		t.Fatal(err)
	}

	refA := Ref{RepositoryRef: RepositoryRef{Source: "a", Repository: "o/r"}, Name: "prod"}
	refB := Ref{RepositoryRef: RepositoryRef{Source: "b", Repository: "o/r"}, Name: "prod"}
	if _, err := c.Create(t.Context(), refA); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Get(t.Context(), refB); !errors.Is(err, ErrNotFound) {
		t.Fatalf("environment leaked across sources: %v", err)
	}

	e, err := c.Get(t.Context(), refA)
	if err != nil || e.Source != "a" {
		t.Fatalf("source A %+v %v", e, err)
	}

	if len(a.calls()) != 3 || len(b.calls()) != 1 {
		t.Fatalf("requests crossed sources: a=%v b=%v", a.calls(), b.calls())
	}
}

func TestInvalidInput(t *testing.T) {
	c := testClient(t, forgeauth.GitHub, refuse(t))
	for _, tc := range []struct {
		ref  Ref
		want error
	}{
		{Ref{RepositoryRef: repo, Name: ""}, ErrInvalid},
		{Ref{RepositoryRef: repo, Name: " prod"}, ErrInvalid},
		{Ref{RepositoryRef: repo, Name: ".."}, ErrInvalid},
		{Ref{RepositoryRef: repo, Name: "a\nb"}, ErrInvalid},
		{Ref{RepositoryRef: repo, Name: "\xff"}, ErrInvalid},
		{Ref{RepositoryRef: repo, Name: strings.Repeat("x", MaxNameLength+1)}, ErrInvalid},
		{Ref{RepositoryRef: RepositoryRef{Source: "source", Repository: "o/../r"}, Name: "prod"}, ErrInvalid},
		{Ref{RepositoryRef: RepositoryRef{Source: "source", Repository: "g/sub/r"}, Name: "prod"}, ErrInvalid},
		{Ref{RepositoryRef: RepositoryRef{Source: "", Repository: "o/r"}, Name: "prod"}, ErrInvalid},
		{Ref{RepositoryRef: RepositoryRef{Source: "missing", Repository: "o/r"}, Name: "prod"}, ErrUnknownSource},
	} {
		for name, op := range operations(t, c) {
			if err := op(tc.ref); !errors.Is(err, tc.want) {
				t.Errorf("%s %+v: %v, want %v", name, tc.ref, err, tc.want)
			}
		}
	}

	if _, err := c.List(t.Context(), RepositoryRef{Source: "source", Repository: "o"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestNewValidation(t *testing.T) {
	s := serve(t, "a", forgeauth.GitHub, refuse(t))
	bad := Source{ID: "b", Session: &forgeauth.Session{Kind: "svn", BaseURL: "http://x", Client: http.DefaultClient}}
	for _, tc := range []struct {
		sources []Source
		want    error
	}{
		{[]Source{s, s}, ErrInvalid},
		{[]Source{{ID: " ", Session: s.Session}}, ErrInvalid},
		{[]Source{{ID: "a"}}, ErrInvalid},
		{[]Source{bad}, ErrUnsupported},
	} {
		if _, err := New(tc.sources...); !errors.Is(err, tc.want) {
			t.Errorf("New %v: %v, want %v", tc.sources, err, tc.want)
		}
	}
}

func TestSupportMatrix(t *testing.T) {
	c, err := New(
		serve(t, "github", forgeauth.GitHub, refuse(t)),
		serve(t, "gitlab", forgeauth.GitLab, refuse(t)),
		serve(t, "forgejo", forgeauth.Forgejo, refuse(t)),
	)
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]Capabilities{
		"github":  {List: true, Get: true, Create: true, Delete: true},
		"gitlab":  {},
		"forgejo": {},
	}
	for _, info := range c.Sources() {
		if info.Capabilities != want[info.ID] {
			t.Errorf("%s capabilities %+v", info.ID, info.Capabilities)
		}
	}

	for _, id := range []string{"gitlab", "forgejo"} {
		ref := Ref{RepositoryRef: RepositoryRef{Source: id, Repository: "group/sub/r"}, Name: "prod"}
		for name, op := range operations(t, c) {
			if err := op(ref); !errors.Is(err, ErrUnsupported) {
				t.Errorf("%s %s: %v", id, name, err)
			}
		}

		if _, err := c.List(t.Context(), ref.RepositoryRef); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s list: %v", id, err)
		}
	}
}

func TestGitHubHasNoNativeStopOrRestart(t *testing.T) {
	c := testClient(t, forgeauth.GitHub, refuse(t))
	ref := Ref{RepositoryRef: repo, Name: "prod"}

	if _, err := c.Stop(t.Context(), ref); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("stop %v", err)
	}
	if _, err := c.Restart(t.Context(), ref); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("restart %v", err)
	}
	if _, err := c.Stop(t.Context(), Ref{RepositoryRef: repo}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid stop %v", err)
	}
}

func TestUpstreamErrors(t *testing.T) {
	for _, tc := range []struct {
		code int
		want error
	}{
		{http.StatusUnauthorized, forgehttp.ErrUnauthorized},
		{http.StatusForbidden, forgehttp.ErrForbidden},
		{http.StatusInternalServerError, nil},
	} {
		c := testClient(t, forgeauth.GitHub, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			fmt.Fprint(w, `{"message":"upstream failure"}`)
		}))

		for name, op := range operations(t, c) {
			err := op(Ref{RepositoryRef: repo, Name: "prod"})
			if name == "stop" || name == "restart" {
				continue
			}

			var fe *forgehttp.Error
			if !errors.As(err, &fe) || fe.StatusCode != tc.code || errors.Is(err, ErrNotFound) {
				t.Errorf("%d %s: %v", tc.code, name, err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("%d %s: %v, want %v", tc.code, name, err, tc.want)
			}
		}

		var fe *forgehttp.Error
		if _, err := c.List(t.Context(), repo); !errors.As(err, &fe) || fe.StatusCode != tc.code {
			t.Errorf("%d list: %v", tc.code, err)
		}
	}
}

func TestMalformedResponses(t *testing.T) {
	for _, body := range []string{`null`, `{"id":1}`, `{"id":1,"name":"other"}`, `{"environments":null}`, `[`} {
		c := testClient(t, forgeauth.GitHub, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, body)
		}))

		if _, err := c.Get(t.Context(), Ref{RepositoryRef: repo, Name: "prod"}); err == nil {
			t.Errorf("get accepted %s", body)
		}
		if _, err := c.List(t.Context(), repo); err == nil {
			t.Errorf("list accepted %s", body)
		}
	}
}

func TestListPaging(t *testing.T) {
	pages := 0
	c := testClient(t, forgeauth.GitHub, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		q := r.URL.Query()
		if q.Get("per_page") != "100" || q.Get("page") != fmt.Sprint(pages) {
			t.Errorf("query %v", q)
		}
		if pages == 1 {
			// Only the link's presence is used; its URL is never followed.
			w.Header().Set("Link", `<https://untrusted.invalid/next>; rel="next"`)
		}

		fmt.Fprintf(w, `{"environments":[{"id":%d,"name":"env-%d"}]}`, pages, pages)
	}))

	list, err := c.List(t.Context(), repo)
	if err != nil || len(list) != 2 || list[1].Name != "env-2" || list[1].ID != "2" {
		t.Fatalf("list %+v %v", list, err)
	}
}

func TestListLimit(t *testing.T) {
	c := testClient(t, forgeauth.GitHub, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<https://untrusted.invalid/next>; rel="next"`)
		fmt.Fprint(w, `{"environments":[]}`)
	}))

	if _, err := c.List(t.Context(), repo); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("unbounded listing %v", err)
	}
}

// operations wraps every action that takes a Ref.
func operations(t *testing.T, c *Client) map[string]func(Ref) error {
	t.Helper()
	ctx := t.Context()

	return map[string]func(Ref) error{
		"get":     func(r Ref) error { _, err := c.Get(ctx, r); return err },
		"create":  func(r Ref) error { _, err := c.Create(ctx, r); return err },
		"delete":  func(r Ref) error { return c.Delete(ctx, r) },
		"stop":    func(r Ref) error { _, err := c.Stop(ctx, r); return err },
		"restart": func(r Ref) error { _, err := c.Restart(ctx, r); return err },
	}
}
