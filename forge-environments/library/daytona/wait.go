package daytona

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

// ErrNotReady means a sandbox did not reach the wanted state within
// Config.ReadyTimeout. The sandbox may still exist and needs cleanup.
var ErrNotReady = errors.New("daytona: sandbox not ready")

// waitFor polls a sandbox until done accepts its state. It fails when the
// sandbox is removed or errored, when ctx ends, or after the ready timeout.
func (p *Provider) waitFor(ctx context.Context, handle string, done func(string) bool) (Sandbox, error) {
	waitCtx, cancel := context.WithTimeout(ctx, p.client.cfg.readyTimeout)
	defer cancel()

	for {
		sb, err := p.client.GetSandbox(waitCtx, handle)
		if err != nil {
			return sb, p.waitError(ctx, err)
		}
		if done(sb.State) {
			return sb, nil
		}
		if isFailed(sb.State) {
			return sb, p.failure(sb)
		}
		if err = sleep(waitCtx, p.client.cfg.pollInterval); err != nil {
			return sb, p.waitError(ctx, err)
		}
	}
}

// settle waits until the sandbox leaves busy states such as starting.
func (p *Provider) settle(ctx context.Context, handle string) (Sandbox, error) {
	return p.waitFor(ctx, handle, isSettled)
}

// waitError reports the caller's cancellation as is, and the provider's own
// deadline as ErrNotReady.
func (p *Provider) waitError(parent context.Context, err error) error {
	if parent.Err() != nil {
		return fmt.Errorf("daytona: wait interrupted: %w", parent.Err())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w after %s", ErrNotReady, p.client.cfg.readyTimeout)
	}

	return err
}

func (p *Provider) failure(sb Sandbox) error {
	if sb.ErrorReason == "" {
		return fmt.Errorf("%w: daytona sandbox is %s", environments.ErrProvider, sb.State)
	}

	reason := p.client.message([]byte(sb.ErrorReason))
	return fmt.Errorf("%w: daytona sandbox is %s: %s", environments.ErrProvider, sb.State, reason)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func isStarted(state string) bool {
	return state == StateStarted
}

func isSettled(state string) bool {
	return state == StateStarted || isStopped(state) || isFailed(state)
}
