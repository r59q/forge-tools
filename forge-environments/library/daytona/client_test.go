package daytona

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

func TestResolveRunningSandbox(t *testing.T) {
	fake := newFakeDaytona(t)
	p := fake.provider()
	ctx := context.Background()

	inst, err := p.Create(ctx, onDemandRequest(environments.Spec{}))
	if err != nil {
		t.Fatal(err)
	}

	sb, err := p.Resolve(ctx, inst.Handle)
	if err != nil {
		t.Fatal(err)
	}
	if sb.ID != inst.Handle || sb.ToolboxProxyURL != fake.server.URL+testToolbox {
		t.Fatalf("sandbox %+v", sb)
	}

	var out struct {
		ExitCode int    `json:"exitCode"`
		Result   string `json:"result"`
	}
	err = p.Client().Toolbox(ctx, sb, http.MethodPost, "/process/execute", map[string]string{"command": "true"}, &out)
	if err != nil || out.Result != "ok" {
		t.Fatalf("toolbox = %+v, %v", out, err)
	}

	calls := fake.callLog()
	if calls[len(calls)-1] != "POST /toolbox/{h}/process/execute" {
		t.Fatalf("calls %v", calls)
	}

	if err = p.Stop(ctx, inst.Handle); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Resolve(ctx, inst.Handle); !errors.Is(err, environments.ErrInactive) {
		t.Fatalf("resolve stopped: %v", err)
	}
}

func TestToolboxRequiresSecureURL(t *testing.T) {
	c, err := NewClient(Config{APIKey: testKey})
	if err != nil {
		t.Fatal(err)
	}

	for _, sb := range []Sandbox{
		{ID: "sb"},
		{ID: "sb", ToolboxProxyURL: "http://proxy.example.com/toolbox"},
	} {
		err = c.Toolbox(context.Background(), sb, http.MethodGet, "/x", nil, nil)
		if !errors.Is(err, environments.ErrProvider) {
			t.Fatalf("toolbox %+v: %v", sb, err)
		}
	}
}

func TestAPIErrorsRedactKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "no sandbox for key "+testKey)
	}))
	t.Cleanup(srv.Close)

	c, err := NewClient(Config{APIKey: testKey, APIURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.GetSandbox(context.Background(), "sb/../x")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !errors.Is(err, environments.ErrNotFound) {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), testKey) || !strings.Contains(err.Error(), redacted) {
		t.Fatalf("message %q", err.Error())
	}
}

func TestClientRefusesRedirects(t *testing.T) {
	leaked := make(chan string, 1)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		leaked <- r.Header.Get("Authorization")
	}))
	t.Cleanup(other.Close)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	c, err := NewClient(Config{APIKey: testKey, APIURL: srv.URL, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.GetSandbox(context.Background(), "sb")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusFound {
		t.Fatalf("err %v", err)
	}
	select {
	case h := <-leaked:
		t.Fatalf("redirect followed with %q", h)
	default:
	}
}

func TestClientRejectsMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{not json"))
	}))
	t.Cleanup(srv.Close)

	c, err := NewClient(Config{APIKey: testKey, APIURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = c.GetSandbox(context.Background(), "sb"); !errors.Is(err, environments.ErrProvider) {
		t.Fatalf("err %v", err)
	}
}

func TestClientTransportErrorIsSafe(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	c, err := NewClient(Config{APIKey: testKey, APIURL: url})
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.GetSandbox(context.Background(), "sb")
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Fatalf("err %v", err)
	}
}
