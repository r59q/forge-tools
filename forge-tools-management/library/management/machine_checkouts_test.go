package management

import (
	"context"
	"errors"
	"testing"

	"github.com/r59q/forge-tools/forge-connector/library/broker"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

func TestMachineCheckoutProxyURL(t *testing.T) {
	for _, origin := range []string{"https://proxy.example.test/", "http://127.0.0.1:8081", "http://[::1]:8081"} {
		if err := ValidateMachineCheckoutProxyURL(origin); err != nil {
			t.Errorf("valid proxy origin rejected: %v", err)
		}
	}
	for _, origin := range []string{
		"http://proxy.example.test", "https://proxy.example.test/path", "https://proxy.example.test?",
		"https://proxy.example.test/#", "https://user:token@proxy.example.test", "https:///path", "//proxy.example.test",
	} {
		if err := ValidateMachineCheckoutProxyURL(origin); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid proxy origin: got %v", err)
		}
	}
}

type legacyCheckoutBroker struct{ *broker.Manager }

func (b legacyCheckoutBroker) RegisterClient(ctx context.Context, c broker.Client, token forgeauth.StaticToken) (broker.Client, error) {
	c.CheckoutOnly = false
	return b.Manager.RegisterClient(ctx, c, token)
}

func TestMachineCheckoutProvisioningRequiresBrokerRestriction(t *testing.T) {
	ctx := t.Context()
	m, host, _ := connector(t)
	c := New(Config{Connector: legacyCheckoutBroker{m}, MachineCheckoutProxyURL: "https://proxy.example.test"})
	conn, err := c.AddConnection(ctx, NewConnection{Kind: forgeauth.GitLab, Host: host, Credential: goodToken})
	if err != nil {
		t.Fatal(err)
	}
	access, err := c.ProvisionMachineCheckout(ctx, "synthetic", []string{conn.ID})
	if access.Token != "" || !errors.Is(err, ErrUnavailable) {
		t.Fatal("provisioning must withhold unrestricted credentials")
	}
	if clients, err := m.ListClients(ctx); err != nil || len(clients) != 0 {
		t.Fatalf("unexpected client after failed provisioning: %v", err)
	}
}

func TestListConnectionsReportsMachineCheckoutProxyConfigured(t *testing.T) {
	ctx := t.Context()
	m, _, _ := connector(t)
	unconfigured, err := New(Config{Connector: m}).ListConnections(ctx)
	if err != nil || !unconfigured.Configured || unconfigured.MachineCheckoutProxyConfigured {
		t.Fatalf("without proxy URL = %+v, %v", unconfigured, err)
	}

	configured, err := New(Config{Connector: m, MachineCheckoutProxyURL: "https://proxy.example.test"}).ListConnections(ctx)
	if err != nil || !configured.Configured || !configured.MachineCheckoutProxyConfigured {
		t.Fatalf("with proxy URL = %+v, %v", configured, err)
	}
}
