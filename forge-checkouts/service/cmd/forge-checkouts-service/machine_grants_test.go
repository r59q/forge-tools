package main

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/r59q/forge-tools/forge-checkouts/library/checkouts"
	"github.com/r59q/forge-tools/forge-checkouts/service/internal/testrepo"
	"github.com/r59q/forge-tools/forge-checkouts/service/storage"
	"github.com/r59q/forge-tools/forge-connector/library/broker"
	"github.com/r59q/forge-tools/forge-connector/library/proxy"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth/github"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgehttp"
	"github.com/r59q/forge-tools/forge-core/servicekit"
)

func TestMachineCheckoutGrants(t *testing.T) {
	ctx := t.Context()
	repo := testrepo.New(t)
	want := testrepo.Git(t, repo, "rev-parse", "HEAD")
	b, url, allowed, denied := machineCheckoutProxy(t, newGitHTTPFixture(t, repo).url)
	a, grant := machineCheckout(t, b, url, "worker-one", allowed)
	other, _ := machineCheckout(t, b, url, "worker-two", allowed)
	input := checkouts.Input{Repository: checkouts.Repository{Source: string(allowed), Path: "owner/repo"}}
	assertMachineClone(t, a, input, want)
	assertMachineClone(t, other, input, want)

	outOfScope := input
	outOfScope.Repository.Source = string(denied)
	if _, err := a.Create(ctx, outOfScope); !errors.Is(err, checkouts.ErrNotFound) {
		t.Fatalf("out-of-scope checkout: %v", err)
	}
	if err := b.DeleteClient(ctx, grant.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Create(ctx, input); !errors.Is(err, forgehttp.ErrUnauthorized) {
		t.Fatalf("withdrawn checkout: %v", err)
	}
	assertMachineClone(t, other, input, want)
}

func machineCheckoutProxy(t *testing.T, forgeURL string) (*broker.Manager, string, broker.ID, broker.ID) {
	t.Helper()
	ctx := t.Context()
	reg := &forgeauth.Registry{}
	if err := reg.Register(github.Provider{}); err != nil {
		t.Fatal(err)
	}
	seal, err := broker.NewAESGCMSealer(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	b, err := broker.NewManager(&broker.MemoryStore{}, seal, reg)
	if err != nil {
		t.Fatal(err)
	}
	f, err := b.RegisterForge(ctx, broker.Forge{Kind: forgeauth.GitHub, BaseURL: forgeURL + "/api/v3", GitBaseURL: forgeURL + "/git"})
	if err != nil {
		t.Fatal(err)
	}
	allowed := checkoutConnection(t, b, f.ID, "allowed")
	denied := checkoutConnection(t, b, f.ID, "denied")
	_, token, err := b.CreateClientForAll(ctx, "trusted proxy", true)
	if err != nil {
		t.Fatal(err)
	}
	adapter := checkoutBroker{Manager: b, token: token}
	h, err := proxy.New(proxy.Config{Verifier: adapter, TokenIssuer: adapter, Connections: b, Registry: reg, AllowGitPush: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return b, server.URL, allowed, denied
}

type checkoutBroker struct {
	*broker.Manager
	token forgeauth.StaticToken
}

func (b checkoutBroker) IssueToken(ctx context.Context, id broker.ID) (broker.IssuedToken, error) {
	return b.Manager.IssueToken(ctx, b.token, id)
}

func (b checkoutBroker) Connection(ctx context.Context, id broker.ID) (forgeauth.Connection, error) {
	issued, err := b.IssueToken(ctx, id)
	return forgeauth.Connection{Kind: issued.Kind, BaseURL: issued.BaseURL}, err
}

func checkoutConnection(t *testing.T, b *broker.Manager, forgeID broker.ID, name string) broker.ID {
	t.Helper()
	conn, err := b.CreateConnection(t.Context(), forgeID, name, forgeFixtureToken)
	if err != nil {
		t.Fatal(err)
	}
	return conn.ID
}

func machineCheckout(t *testing.T, b *broker.Manager, url, name string, allowed broker.ID) (*checkouts.Manager, broker.Client) {
	t.Helper()
	ctx := t.Context()
	grant, token, err := b.CreateCheckoutClient(ctx, name, []broker.ID{allowed})
	if err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(t.TempDir(), "connector-token")
	if err := os.WriteFile(tokenFile, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	discover, err := discovery(ctx, settings{Settings: servicekit.Settings{
		ConnectorURL: url, ConnectorTokenFile: tokenFile,
	}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store, err := storage.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	m, err := checkouts.New(ctx, dir, store, discover)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m, grant
}

func assertMachineClone(t *testing.T, m *checkouts.Manager, input checkouts.Input, want string) {
	t.Helper()
	w, err := m.Create(t.Context(), input)
	if err != nil || w.Revision != want || testrepo.Git(t, w.Location, "rev-parse", "HEAD") != want {
		t.Fatalf("machine clone did not produce the fixture revision: %v", err)
	}
}
