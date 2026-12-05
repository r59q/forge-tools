package management

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/r59q/forge-tools/forge-connector/library/broker"
	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

const machineCheckoutPrefix = "machine-checkouts/"

// MachineCheckoutAccess supplies the proxy origin and a private fetch token.
// The token is returned at provisioning time and is redacted by its type.
type MachineCheckoutAccess struct {
	ProxyURL string
	Token    forgeauth.StaticToken
}

// ValidateMachineCheckoutProxyURL accepts HTTPS origins and loopback HTTP
// origins for local testing.
func ValidateMachineCheckoutProxyURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		strings.ContainsAny(raw, "?#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return ErrInvalid
	}
	if u.Scheme == "https" || (u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return nil
	}
	return ErrInvalid
}

// ProvisionMachineCheckout replaces this machine's checkout grant with a fresh
// token for the exact connection IDs selected by the operator.
func (c *Client) ProvisionMachineCheckout(ctx context.Context, machineID string, connections []string) (MachineCheckoutAccess, error) {
	if c.connector == nil || c.checkoutURL == "" {
		return MachineCheckoutAccess{}, ErrNotConfigured
	}
	if !validGrantID(machineID) || len(connections) == 0 {
		return MachineCheckoutAccess{}, ErrInvalid
	}
	if err := ValidateMachineCheckoutProxyURL(c.checkoutURL); err != nil {
		return MachineCheckoutAccess{}, err
	}
	ids, err := c.checkoutConnections(ctx, connections)
	if err != nil {
		return MachineCheckoutAccess{}, err
	}

	c.checkoutMu.Lock()
	defer c.checkoutMu.Unlock()
	token, err := c.replaceMachineCheckout(ctx, machineCheckoutPrefix+machineID, ids)
	if err != nil {
		return MachineCheckoutAccess{}, err
	}
	return MachineCheckoutAccess{ProxyURL: strings.TrimSuffix(c.checkoutURL, "/"), Token: token}, nil
}

func (c *Client) replaceMachineCheckout(ctx context.Context, name string, ids []broker.ID) (forgeauth.StaticToken, error) {
	if err := c.withdrawMachineCheckout(ctx, name); err != nil {
		return "", err
	}
	var random [32]byte
	_, _ = rand.Read(random[:])
	token := forgeauth.StaticToken(hex.EncodeToString(random[:]))
	client, err := c.connector.RegisterClient(ctx, broker.Client{Name: name, Connections: ids, CheckoutOnly: true}, token)
	if err != nil {
		return "", connectorError(ctx, err)
	}
	if !client.CheckoutOnly || client.AllConnections || client.CanIssueTokens {
		// An older broker can ignore the restriction. Withhold the token and
		// clean up the registration. Withdrawal by machine ID can retry deletion.
		_ = c.connector.DeleteClient(ctx, client.ID)
		return "", ErrUnavailable
	}
	return token, nil
}

func (c *Client) checkoutConnections(ctx context.Context, ids []string) ([]broker.ID, error) {
	existing, err := c.connector.ListConnections(ctx)
	if err != nil {
		return nil, connectorError(ctx, err)
	}
	grants := make([]broker.ID, 0, len(ids))
	for _, id := range ids {
		if !validGrantID(id) {
			return nil, ErrInvalid
		}
		if !slices.ContainsFunc(existing, func(conn broker.Connection) bool { return conn.ID == broker.ID(id) }) {
			return nil, ErrNotFound
		}
		grants = append(grants, broker.ID(id))
	}
	slices.Sort(grants)
	return slices.Compact(grants), nil
}

// WithdrawMachineCheckout deletes this machine's grant. An absent grant is
// already withdrawn.
func (c *Client) WithdrawMachineCheckout(ctx context.Context, machineID string) error {
	if c.connector == nil {
		return ErrNotConfigured
	}
	if !validGrantID(machineID) {
		return ErrInvalid
	}
	c.checkoutMu.Lock()
	defer c.checkoutMu.Unlock()
	return c.withdrawMachineCheckout(ctx, machineCheckoutPrefix+machineID)
}

func (c *Client) withdrawMachineCheckout(ctx context.Context, name string) error {
	clients, err := c.connector.ListClients(ctx)
	if err != nil {
		return connectorError(ctx, err)
	}
	for _, client := range clients {
		if client.Name != name {
			continue
		}
		if err := c.connector.DeleteClient(ctx, client.ID); err != nil && !errors.Is(err, broker.ErrNotFound) {
			return connectorError(ctx, err)
		}
	}
	return nil
}

func validGrantID(id string) bool {
	const allowed = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"
	return len(id) > 0 && len(id) <= 64 && strings.Trim(id, allowed) == ""
}
