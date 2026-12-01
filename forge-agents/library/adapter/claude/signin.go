package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
)

const (
	setupFile     = "setup.json"
	profilePrefix = "login-"
	setupWindow   = 15 * time.Minute
)

// flow contains only service-owned bookkeeping. Claude alone opens its credential files.
type flow struct {
	Phase    credential.Phase
	Profile  string
	Deadline time.Time
}

func (f flow) config(home string) string { return filepath.Join(home, f.Profile) }

func readFlow(home string) (flow, error) {
	path := filepath.Join(home, setupFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return flow{Phase: credential.Denied}, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 4096 {
		return flow{}, credential.ErrStorage
	}
	b, err := os.ReadFile(path) //nolint:gosec // fixed service metadata in an authorized private home.
	var f flow
	if err != nil || json.Unmarshal(b, &f) != nil {
		return flow{}, credential.ErrStorage
	}
	switch f.Phase {
	case credential.Pending, credential.Completed:
		if !strings.HasPrefix(f.Profile, profilePrefix) || filepath.Base(f.Profile) != f.Profile {
			return flow{}, credential.ErrStorage
		}
	case credential.Cancelled, credential.Denied, credential.Expired:
		if f.Profile != "" {
			return flow{}, credential.ErrStorage
		}
	default:
		return flow{}, credential.ErrStorage
	}
	return f, nil
}

func (f flow) save(home string) error {
	file, err := os.CreateTemp(home, ".setup-*")
	if err != nil {
		return credential.ErrStorage
	}
	defer func() { _ = os.Remove(file.Name()) }()
	err = json.NewEncoder(file).Encode(f)
	if closeErr := file.Close(); err != nil || closeErr != nil || os.Rename(file.Name(), filepath.Join(home, setupFile)) != nil {
		return credential.ErrStorage
	}
	return nil
}

// end drops the CLI-owned directory as a unit, without inspecting its contents.
func (f flow) end(home string, phase credential.Phase) (credential.Progress, error) {
	if f.Profile != "" {
		if err := os.RemoveAll(f.config(home)); err != nil {
			return credential.Progress{}, credential.ErrStorage
		}
	}
	return credential.Progress{Phase: phase}, (flow{Phase: phase}).save(home)
}

func (f flow) progress() credential.Progress {
	progress := credential.Progress{Phase: f.Phase}
	if f.Phase == credential.Pending {
		progress.Instruction = "Ask your operator to open the private Claude login terminal for profile " + f.Profile +
			". Complete claude auth login --claudeai there within 15 minutes. Enter any browser code only in Claude. Then check sign-in here."
	}
	return progress
}

// SignIn observes a login completed directly in Claude, outside the service.
func (p *Provider) SignIn(ctx context.Context, home string, action credential.Action) (credential.Progress, error) {
	lock, _ := p.locks.LoadOrStore(home, new(sync.Mutex))
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if err := ctx.Err(); err != nil {
		return credential.Progress{}, err
	}
	f, err := readFlow(home)
	if err != nil {
		return credential.Progress{}, err
	}
	switch action {
	case credential.SignOut:
		return f.end(home, credential.Cancelled)
	case credential.Cancel:
		if f.Phase == credential.Pending {
			return f.end(home, credential.Cancelled)
		}
	case credential.Start, credential.Poll:
		if f.Phase == credential.Pending || f.Phase == credential.Completed {
			return p.observe(ctx, home, f, action)
		}
		if action == credential.Start {
			return begin(home)
		}
	default:
		return credential.Progress{}, credential.ErrUnsupported
	}
	return f.progress(), nil
}

func (p *Provider) observe(ctx context.Context, home string, f flow, action credential.Action) (credential.Progress, error) {
	if f.Phase == credential.Pending {
		if !time.Now().Before(f.Deadline) {
			return f.end(home, credential.Expired)
		}
		// The private terminal can signal native failure without forwarding its output.
		if _, err := os.Lstat(filepath.Join(f.config(home), "login-failed")); err == nil {
			return f.end(home, credential.Denied)
		} else if !errors.Is(err, os.ErrNotExist) {
			return credential.Progress{}, credential.ErrStorage
		}
	}
	state, err := p.status(ctx, home, f.config(home))
	if err := ctx.Err(); err != nil {
		return credential.Progress{}, err
	}
	if err != nil {
		return credential.Progress{}, err
	}
	if f.Phase == credential.Completed {
		if state == credential.Ready {
			return f.progress(), nil
		}
		if action == credential.Poll {
			return credential.Progress{Phase: credential.Denied}, nil
		}
		// Subscriber requested a new login after Claude confirmed the old one is unusable.
		if _, err := f.end(home, credential.Denied); err != nil {
			return credential.Progress{}, err
		}
		return begin(home)
	}
	switch {
	case !time.Now().Before(f.Deadline):
		return f.end(home, credential.Expired)
	case state == credential.Missing:
		return f.progress(), nil
	case state == credential.Ready:
		f.Phase = credential.Completed
		return f.progress(), f.save(home)
	default:
		return f.end(home, credential.Denied)
	}
}

func begin(home string) (credential.Progress, error) {
	dir, err := os.MkdirTemp(home, profilePrefix+"*")
	if err != nil {
		return credential.Progress{}, credential.ErrStorage
	}
	f := flow{Phase: credential.Pending, Profile: filepath.Base(dir), Deadline: time.Now().Add(setupWindow)}
	if err := f.save(home); err != nil {
		_ = os.Remove(dir)
		return credential.Progress{}, err
	}
	return f.progress(), nil
}
