package codex

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

const (
	deviceURL      = "https://auth.openai.com/codex/device"
	deviceLifetime = 15 * time.Minute
	startTimeout   = 20 * time.Second
)

// All fields are protected by Provider.mu.
type deviceFlow struct {
	deadline time.Time
	cancel   context.CancelFunc
	changed  chan struct{}
	progress credential.Progress
	err      error
}

func (f *deviceFlow) update(phase credential.Phase, instruction string, err error) {
	f.progress = credential.Progress{Phase: phase, Instruction: instruction}
	f.err = err
	if f.changed != nil {
		close(f.changed)
		f.changed = nil
	}
}

// SignIn starts, polls, cancels or removes the native login for one private home.
func (p *Provider) SignIn(ctx context.Context, home string, action credential.Action) (credential.Progress, error) {
	if err := ctx.Err(); err != nil {
		return credential.Progress{}, err
	}
	if action == credential.Start {
		return p.startDevice(ctx, home)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.flows[home]
	if action == credential.SignOut {
		if err := os.Remove(filepath.Join(home, authFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return credential.Progress{}, credential.ErrStorage
		}
	}
	switch action {
	case credential.SignOut, credential.Cancel:
		if f != nil && (f.progress.Phase == credential.Pending || action == credential.SignOut) {
			f.finish(credential.Cancelled, nil)
		}
		if f == nil && action == credential.SignOut {
			f = &deviceFlow{progress: credential.Progress{Phase: credential.Cancelled}}
			p.flows[home] = f
		}
	case credential.Poll:
	default:
		return credential.Progress{}, credential.ErrUnsupported
	}
	if f == nil {
		return credential.Progress{Phase: credential.Denied}, nil
	}
	return p.progress(f)
}

func (p *Provider) progress(f *deviceFlow) (credential.Progress, error) {
	if f.progress.Phase == credential.Pending && !time.Now().Before(f.deadline) {
		f.finish(credential.Expired, nil)
	}
	return f.progress, f.err
}

func (f *deviceFlow) finish(phase credential.Phase, err error) {
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	f.update(phase, "", err)
}

func (p *Provider) startDevice(ctx context.Context, home string) (credential.Progress, error) {
	ctx, stopWaiting := context.WithTimeout(ctx, startTimeout)
	defer stopWaiting()
	p.mu.Lock()
	if err := p.lifetime.Err(); err != nil {
		p.mu.Unlock()
		return credential.Progress{}, err
	}
	f := p.flows[home]
	if f == nil || f.progress.Phase != credential.Pending || !time.Now().Before(f.deadline) {
		f = p.beginDevice(home) //nolint:contextcheck // the device process outlives the initiating request.
	}
	changed := f.changed
	p.mu.Unlock()
	if changed != nil {
		select {
		case <-ctx.Done():
			p.mu.Lock()
			defer p.mu.Unlock()
			if f.changed != nil {
				f.finish(credential.Cancelled, nil)
			}
			return credential.Progress{}, ctx.Err()
		case <-changed:
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.progress(f)
}

func (p *Provider) beginDevice(home string) *deviceFlow {
	deadline := time.Now().Add(deviceLifetime)
	ctx, cancel := context.WithDeadline(p.lifetime, deadline)
	f := &deviceFlow{deadline: deadline, cancel: cancel, changed: make(chan struct{}),
		progress: credential.Progress{Phase: credential.Pending}}
	p.flows[home] = f
	p.devices.Go(func() { p.runDevice(ctx, home, f) })
	return f
}

func (p *Provider) runDevice(ctx context.Context, home string, f *deviceFlow) {
	stage, err := os.MkdirTemp(home, ".device-*")
	if err != nil {
		p.endDevice(f, credential.Denied, credential.ErrStorage)
		return
	}
	defer func() { _ = os.RemoveAll(stage) }()
	args := append(accountArgs(), "login", "--device-auth")
	exit, err := (executor.Local{StderrLimit: 4096}).Run(ctx, p.command(stage, args), func(r io.Reader) {
		readDevicePrompt(r, func(code string) {
			p.publishCode(f, code)
		})
	})
	p.completeDevice(ctx, f, home, stage, exit, err)
}

func (p *Provider) publishCode(f *deviceFlow, code string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if f.progress.Phase != credential.Pending || f.progress.Instruction != "" || !time.Now().Before(f.deadline) {
		return
	}
	instruction := fmt.Sprintf("Open %s, sign in to ChatGPT, and enter %s within 15 minutes. "+
		"Continue only if you started this sign-in. Keep the code private.", deviceURL, code)
	f.update(credential.Pending, instruction, nil)
}

func (p *Provider) completeDevice(ctx context.Context, f *deviceFlow, home, stage string, exit executor.Exit, err error) {
	if errors.Is(err, context.DeadlineExceeded) || bytes.Contains(exit.Stderr, []byte("device auth timed out after 15 minutes")) {
		p.endDevice(f, credential.Expired, nil)
		return
	}
	if errors.Is(err, context.Canceled) {
		p.endDevice(f, credential.Cancelled, nil)
		return
	}
	if deviceUnsupported(exit.Stderr) {
		p.endDevice(f, credential.Denied, credential.ErrUnsupported)
		return
	}
	if err != nil || exit.Code != 0 {
		p.endDevice(f, credential.Denied, nil)
		return
	}
	if _, err := accountSecrets(stage); err != nil || !p.accountStatus(ctx, stage) {
		p.endDevice(f, credential.Denied, nil)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if f.progress.Phase != credential.Pending || ctx.Err() != nil {
		return
	}
	if err := os.Rename(filepath.Join(stage, authFile), filepath.Join(home, authFile)); err != nil {
		f.finish(credential.Denied, credential.ErrStorage)
		return
	}
	f.finish(credential.Completed, nil)
}

func (p *Provider) endDevice(f *deviceFlow, phase credential.Phase, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if f.progress.Phase == credential.Pending {
		if !time.Now().Before(f.deadline) {
			phase, err = credential.Expired, nil
		} else if p.lifetime.Err() != nil {
			phase, err = credential.Cancelled, nil
		}
		f.finish(phase, err)
	}
}

func deviceUnsupported(stderr []byte) bool {
	return bytes.Contains(stderr, []byte("device code login is not enabled")) ||
		bytes.Contains(stderr, []byte("ChatGPT login is disabled")) ||
		bytes.Contains(stderr, []byte("unexpected argument '--device-auth'"))
}

// readDevicePrompt accepts only the pinned CLI's official URL and user-code
// line. Diagnostics and other OAuth fields are never returned to the caller.
func readDevicePrompt(r io.Reader, publish func(string)) {
	lines := bufio.NewScanner(r)
	ansi := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	code := regexp.MustCompile(`^[A-Z0-9]{4,5}-[A-Z0-9]{4,5}$`)
	sawURL, nextIsCode := false, false
	for lines.Scan() {
		line := strings.TrimSpace(ansi.ReplaceAllString(lines.Text(), ""))
		if nextIsCode && code.MatchString(line) {
			publish(line)
			return
		}
		if line == deviceURL {
			sawURL = true
		}
		nextIsCode = sawURL && line == "2. Enter this one-time code (expires in 15 minutes)"
	}
}
