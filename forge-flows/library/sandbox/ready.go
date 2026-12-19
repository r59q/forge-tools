package sandbox

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
)

func (p *Provisioner) waitForReadyAndIsolation(ctx context.Context, resourceID string) (IsolationLevel, error) {
	waitCtx, cancel := context.WithTimeout(ctx, p.readyTimeout)
	defer cancel()

	for {
		insp, err := p.broker.Inspect(waitCtx, resourceID)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if waitCtx.Err() != nil {
				return "", fmt.Errorf("%w: inspect %s timed out: %w", ErrNotReady, resourceID, waitCtx.Err())
			}
			return "", fmt.Errorf("%w: inspect %s: %w", ErrNotReady, resourceID, err)
		}

		level, ready, err := evaluateInspection(insp, p.requiredIsolation)
		if err != nil {
			return "", err
		}
		if ready {
			return level, nil
		}

		if err := p.wait(waitCtx, p.pollInterval); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("%w: sandbox %s did not become ready within %s: %w", ErrNotReady, resourceID, p.readyTimeout, err)
		}
	}
}

func evaluateInspection(insp environments.Inspection, required IsolationLevel) (IsolationLevel, bool, error) {
	if insp.Expired {
		return "", false, fmt.Errorf("%w: sandbox %s expired before becoming ready", ErrNotReady, insp.Resource.ID)
	}

	state := insp.ProviderState
	if state == "" {
		state = insp.Resource.State
	}

	switch state {
	case environments.StateRunning:
		level, err := verifyIsolation(insp.Details, required)
		if err != nil {
			return "", false, err
		}
		return level, true, nil
	case environments.StateCreating, environments.StateRestarting:
		return "", false, nil
	default:
		return "", false, fmt.Errorf("%w: sandbox %s entered non-ready state %q", ErrNotReady, insp.Resource.ID, state)
	}
}

// verifyIsolation checks provider inspection metadata for a recognized process
// isolation boundary. Host-local execution, detached checkouts and undeclared
// environments fail with ErrMissingIsolation.
func verifyIsolation(details map[string]string, required IsolationLevel) (IsolationLevel, error) {
	isoRaw := strings.ToLower(strings.TrimSpace(details["isolation"]))
	classRaw := strings.ToLower(strings.TrimSpace(details["class"]))

	if isoRaw == "" && classRaw == "" {
		return "", fmt.Errorf(
			"%w: provider did not declare process isolation boundary in inspection details (expected \"isolation\" or \"class\")",
			ErrMissingIsolation,
		)
	}

	var detected IsolationLevel
	if isoRaw != "" {
		level, ok := classifyIsolation(isoRaw)
		if !ok {
			return "", fmt.Errorf("%w: unsupported isolation %q (a detached checkout or host process is insufficient)", ErrMissingIsolation, isoRaw)
		}
		detected = level
	}

	if classRaw != "" {
		classLevel, ok := classifyIsolation(classRaw)
		if !ok {
			return "", fmt.Errorf("%w: unsupported sandbox class %q", ErrMissingIsolation, classRaw)
		}
		if detected != "" && detected != classLevel {
			return "", fmt.Errorf("%w: conflicting isolation metadata (isolation=%q, class=%q)", ErrMissingIsolation, isoRaw, classRaw)
		}
		detected = classLevel
	}

	if required == IsolationVM && detected != IsolationVM {
		return "", fmt.Errorf("%w: sandbox provides %q isolation, but %q isolation is required", ErrMissingIsolation, detected, required)
	}

	return detected, nil
}

func classifyIsolation(value string) (IsolationLevel, bool) {
	switch value {
	case "container", "sysbox", "sandbox":
		return IsolationContainer, true
	case "vm", "linux-vm", "microvm", "hardware-vm", "firecracker", "kata":
		return IsolationVM, true
	default:
		return "", false
	}
}

func defaultWait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
