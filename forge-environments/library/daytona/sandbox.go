package daytona

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

// Daytona sandbox states used by the provider. Other vendor states are
// reported raw in inspection details.
const (
	StateCreating        = "creating"
	StateRestoring       = "restoring"
	StateDestroyed       = "destroyed"
	StateDestroying      = "destroying"
	StateStarted         = "started"
	StateStopped         = "stopped"
	StateStarting        = "starting"
	StateStopping        = "stopping"
	StateError           = "error"
	StateBuildFailed     = "build_failed"
	StatePendingBuild    = "pending_build"
	StateBuildingImage   = "building_snapshot"
	StatePullingSnapshot = "pulling_snapshot"
	StateArchived        = "archived"
	StateArchiving       = "archiving"
	StatePausing         = "pausing"
	StatePaused          = "paused"
	StateResuming        = "resuming"
	StateUnknown         = "unknown"
)

// Sandbox is the vendor identity and status of one Daytona sandbox. It holds
// what remote work and preview access need, and never the sandbox env.
type Sandbox struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	State           string `json:"state"`
	DesiredState    string `json:"desiredState"`
	ErrorReason     string `json:"errorReason"`
	Recoverable     bool   `json:"recoverable"`
	Target          string `json:"target"`
	Class           string `json:"sandboxClass"`
	ToolboxProxyURL string `json:"toolboxProxyUrl"`
}

// SandboxRequest is the body of a Daytona create request. The provider never
// sets environment variables, so no secret reaches the workload.
type SandboxRequest struct {
	Name               string            `json:"name"`
	Snapshot           string            `json:"snapshot,omitempty"`
	Target             string            `json:"target,omitempty"`
	Labels             map[string]string `json:"labels,omitempty"`
	Public             bool              `json:"public"`
	AutoStopInterval   *int              `json:"autoStopInterval,omitempty"`
	AutoDeleteInterval int               `json:"autoDeleteInterval"`
}

// CreateSandbox creates a sandbox. Daytona may return it before it is started.
func (c *Client) CreateSandbox(ctx context.Context, req SandboxRequest) (Sandbox, error) {
	var sb Sandbox
	err := c.API(ctx, http.MethodPost, "/sandbox", req, &sb)
	return sb, err
}

// GetSandbox returns a sandbox by ID or name. Removed sandboxes fail with an
// error wrapping environments.ErrNotFound.
func (c *Client) GetSandbox(ctx context.Context, handle string) (Sandbox, error) {
	var sb Sandbox
	err := c.API(ctx, http.MethodGet, sandboxPath(handle, ""), nil, &sb)
	if err == nil && sb.State == StateDestroyed {
		return Sandbox{}, fmt.Errorf("daytona: sandbox destroyed: %w", environments.ErrNotFound)
	}

	return sb, err
}

// StartSandbox starts a stopped, archived or paused sandbox.
func (c *Client) StartSandbox(ctx context.Context, handle string) error {
	return c.API(ctx, http.MethodPost, sandboxPath(handle, "/start"), nil, nil)
}

// StopSandbox stops a started sandbox.
func (c *Client) StopSandbox(ctx context.Context, handle string) error {
	return c.API(ctx, http.MethodPost, sandboxPath(handle, "/stop"), nil, nil)
}

// DeleteSandbox asks Daytona to destroy a sandbox. Destruction finishes
// asynchronously.
func (c *Client) DeleteSandbox(ctx context.Context, handle string) error {
	return c.API(ctx, http.MethodDelete, sandboxPath(handle, ""), nil, nil)
}

func sandboxPath(handle, suffix string) string {
	return "/sandbox/" + url.PathEscape(handle) + suffix
}

// brokerState maps a Daytona state to a broker state. Busy states that occur
// in both running and stopped sandboxes, such as resizing, map to "".
func brokerState(state string) environments.State {
	switch state {
	case StateStarted:
		return environments.StateRunning
	case StateStopped, StateArchived, StatePaused:
		return environments.StateStopped
	case StateCreating, StateUnknown, StatePendingBuild, StateBuildingImage, StatePullingSnapshot:
		return environments.StateCreating
	case StateStarting, StateRestoring, StateResuming:
		return environments.StateRestarting
	case StateStopping, StateArchiving, StatePausing:
		return environments.StateStopping
	case StateDestroying:
		return environments.StateDeleting
	case StateError, StateBuildFailed:
		return environments.StateFailed
	default:
		return ""
	}
}

func isStopped(state string) bool {
	return brokerState(state) == environments.StateStopped
}

func isFailed(state string) bool {
	return state == StateError || state == StateBuildFailed
}
