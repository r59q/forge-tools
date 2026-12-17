package machines

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
)

var (
	// ErrScope means a selected Connector connection ID is invalid.
	ErrScope = errors.New("invalid machine checkout scope")
	// ErrCheckout means scoped Connector access could not be updated.
	ErrCheckout = errors.New("machine checkout service unavailable")
	checkoutID  = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
)

// CheckoutGrants provisions and withdraws fetch access for a paired machine.
type CheckoutGrants interface {
	Provision(ctx context.Context, machineID string, connections []string) (proxyURL, token string, err error)
	Withdraw(ctx context.Context, machineID string) error
}

func (r *Registry) validateScope(connections []string) error {
	if len(connections) > 0 && r.grants == nil {
		return ErrCheckout
	}
	for _, id := range connections {
		if !checkoutID.MatchString(id) {
			return ErrScope
		}
	}
	return nil
}

func (r *Registry) exchange(ctx context.Context, code, expected string) (*pb.ExchangeMachineEnrollmentResponse, error) {
	proof := sha256.Sum256([]byte(code))
	response := &pb.ExchangeMachineEnrollmentResponse{MachineToken: rand.Text()}
	var scope string
	err := r.db.QueryRowContext(ctx, `SELECT machines.id, COALESCE(checkout_scopes.connections, '[]')
		FROM machines LEFT JOIN checkout_scopes ON machines.id = checkout_scopes.machine_id
		WHERE digest = ? AND expires > unixepoch()`, proof[:]).Scan(&response.MachineId, &scope)
	if err != nil {
		return nil, rowError(err, ErrCredential)
	}
	if expected != "" && response.MachineId != expected {
		return nil, ErrCredential
	}
	if err := r.provisionCheckout(ctx, response, scope); err != nil {
		return nil, err
	}
	credential := sha256.Sum256([]byte(response.MachineToken))
	var id string
	err = r.db.QueryRowContext(ctx, `UPDATE machines SET digest = ?, expires = NULL
		WHERE digest = ? AND expires > unixepoch() RETURNING id`, credential[:], proof[:]).Scan(&id)
	if err != nil {
		// The stored scope also allows Retry and Revoke to withdraw after a lost response.
		return nil, errors.Join(rowError(err, ErrCredential), r.withdrawCheckout(ctx, response.MachineId))
	}
	return response, nil
}

func (r *Registry) provisionCheckout(ctx context.Context, response *pb.ExchangeMachineEnrollmentResponse, scope string) error {
	var ids []string
	if json.Unmarshal([]byte(scope), &ids) != nil {
		return ErrStorage
	}
	if len(ids) == 0 {
		return nil
	}
	if r.grants == nil {
		return ErrCheckout
	}
	proxyURL, token, err := r.grants.Provision(ctx, response.MachineId, ids)
	if err != nil || proxyURL == "" || token == "" {
		return ErrCheckout
	}
	response.CheckoutProxyUrl, response.CheckoutToken = proxyURL, token
	return nil
}

func (r *Registry) withdrawCheckout(ctx context.Context, id string) error {
	var scoped bool
	err := r.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM checkout_scopes WHERE machine_id = ?)", id).Scan(&scoped)
	if err != nil {
		return ErrStorage
	}
	if scoped && (r.grants == nil || r.grants.Withdraw(ctx, id) != nil) {
		return ErrCheckout
	}
	return nil
}

// CheckoutConnections returns the approved checkout connection IDs for id.
func (r *Registry) CheckoutConnections(ctx context.Context, id string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var scope string
	err := r.db.QueryRowContext(ctx, `SELECT COALESCE(checkout_scopes.connections, '[]')
		FROM machines LEFT JOIN checkout_scopes ON machines.id = checkout_scopes.machine_id
		WHERE machines.id = ?`, id).Scan(&scope)
	if err != nil {
		return nil, rowError(err, ErrUnavailable)
	}
	var ids []string
	if json.Unmarshal([]byte(scope), &ids) != nil {
		return nil, ErrStorage
	}
	return ids, nil
}
