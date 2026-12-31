package agy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-agents/library/credential"
	"github.com/r59q/forge-tools/forge-agents/library/executor"
)

const (
	loginLifetime    = 15 * time.Minute
	startTimeout     = 20 * time.Second
	completeTimeout  = 25 * time.Second
	oauthCallbackURL = "https://antigravity.google/oauth-callback"
)

// All fields are protected by Provider.mu.
type loginFlow struct {
	deadline  time.Time
	cancel    context.CancelFunc
	stdin     *io.PipeWriter
	submitted bool
	ready     chan struct{}
	done      chan struct{}
	progress  credential.Progress
	err       error
}

func (f *loginFlow) publish(instruction string) {
	f.progress = credential.Progress{
		Phase:        credential.Pending,
		Instruction:  instruction,
		AcceptsInput: true,
	}
	if f.ready != nil {
		close(f.ready)
		f.ready = nil
	}
}

func (f *loginFlow) finish(phase credential.Phase, err error) {
	if f.stdin != nil {
		_ = f.stdin.Close()
		f.stdin = nil
	}
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	f.progress = credential.Progress{Phase: phase}
	f.err = err
	if f.ready != nil {
		close(f.ready)
		f.ready = nil
	}
	if f.done != nil {
		close(f.done)
		f.done = nil
	}
}

// SignIn starts, polls, cancels or signs out of the native Antigravity login
// in the subscriber's private home.
func (p *Provider) SignIn(ctx context.Context, home string, action credential.Action) (credential.Progress, error) {
	if p == nil || p.path == "" {
		return credential.Progress{}, credential.ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return credential.Progress{}, err
	}
	if action == credential.Start {
		return p.startLogin(ctx, home)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if action == credential.SignOut {
		if err := removeHomeOAuth(home); err != nil {
			return credential.Progress{}, err
		}
	}
	f := p.flows[home]
	switch action {
	case credential.SignOut, credential.Cancel:
		if f != nil && (f.progress.Phase == credential.Pending || action == credential.SignOut) {
			f.finish(credential.Cancelled, nil)
		}
		if f == nil && action == credential.SignOut {
			f = &loginFlow{progress: credential.Progress{Phase: credential.Cancelled}}
			p.flows[home] = f
		}
	case credential.Poll:
	default:
		return credential.Progress{}, credential.ErrUnsupported
	}
	if f == nil {
		return credential.Progress{Phase: credential.Denied}, nil
	}
	return p.progressLocked(f)
}

// CompleteSignIn passes the user-pasted Google authorization code or callback
// URL to the pending agy login --no-browser process and waits for completion.
func (p *Provider) CompleteSignIn(ctx context.Context, home, input string) (credential.Progress, error) {
	if p == nil || p.path == "" {
		return credential.Progress{}, credential.ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return credential.Progress{}, err
	}
	trimmed := strings.TrimSpace(input)
	if trimmed == "" || len(trimmed) > 4096 || strings.ContainsAny(trimmed, "\r\n\x00") {
		return credential.Progress{}, credential.ErrUnavailable
	}
	waitCtx, stopWaiting := context.WithTimeout(ctx, completeTimeout)
	defer stopWaiting()

	f, writer, done, progress, err := p.claimSubmission(home)
	if f == nil || err != nil || done == nil {
		return progress, err
	}
	if writer != nil {
		go writeAndClose(writer, trimmed+"\n")
	}
	select {
	case <-done:
	case <-waitCtx.Done():
		return credential.Progress{}, waitCtx.Err()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.progressLocked(f)
}

func (p *Provider) claimSubmission(home string) (*loginFlow, *io.PipeWriter, <-chan struct{}, credential.Progress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.flows[home]
	if f == nil {
		return nil, nil, nil, credential.Progress{Phase: credential.Denied}, nil
	}
	if f.progress.Phase == credential.Pending && !time.Now().Before(f.deadline) {
		f.finish(credential.Expired, nil)
	}
	if f.progress.Phase != credential.Pending {
		return nil, nil, nil, f.progress, f.err
	}
	var w *io.PipeWriter
	if !f.submitted && f.stdin != nil {
		f.submitted = true
		w = f.stdin
		f.stdin = nil
	}
	return f, w, f.done, credential.Progress{}, nil
}

func writeAndClose(w *io.PipeWriter, line string) {
	_, _ = io.WriteString(w, line)
	_ = w.Close()
}

func (p *Provider) progressLocked(f *loginFlow) (credential.Progress, error) {
	if f.progress.Phase == credential.Pending && !time.Now().Before(f.deadline) {
		f.finish(credential.Expired, nil)
	}
	return f.progress, f.err
}

func (p *Provider) startLogin(ctx context.Context, home string) (credential.Progress, error) {
	waitCtx, stopWaiting := context.WithTimeout(ctx, startTimeout)
	defer stopWaiting()
	p.mu.Lock()
	if err := p.lifetime.Err(); err != nil {
		p.mu.Unlock()
		return credential.Progress{}, err
	}
	f := p.flows[home]
	if f == nil || f.progress.Phase != credential.Pending || !time.Now().Before(f.deadline) {
		f = p.beginLoginLocked(home) //nolint:contextcheck // login process outlives the start request.
	}
	ready := f.ready
	p.mu.Unlock()
	if ready != nil {
		select {
		case <-waitCtx.Done():
			p.mu.Lock()
			defer p.mu.Unlock()
			if f.ready != nil {
				f.finish(credential.Cancelled, nil)
			}
			return credential.Progress{}, waitCtx.Err()
		case <-ready:
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.progressLocked(f)
}

func (p *Provider) beginLoginLocked(home string) *loginFlow {
	deadline := time.Now().Add(loginLifetime)
	ctx, cancel := context.WithDeadline(p.lifetime, deadline)
	pr, pw := io.Pipe()
	f := &loginFlow{
		deadline: deadline,
		cancel:   cancel,
		stdin:    pw,
		ready:    make(chan struct{}),
		done:     make(chan struct{}),
		progress: credential.Progress{Phase: credential.Pending},
	}
	p.flows[home] = f
	p.flowsWG.Go(func() {
		defer func() { _ = pr.Close() }()
		p.runLogin(ctx, home, f, pr)
	})
	return f
}

func (p *Provider) runLogin(ctx context.Context, home string, f *loginFlow, stdin io.Reader) {
	stage, err := os.MkdirTemp(home, ".agy-login-*")
	if err != nil {
		p.endLogin(f, credential.Denied, credential.ErrStorage)
		return
	}
	defer func() { _ = os.RemoveAll(stage) }()
	cmd := p.command(stage, []string{"login", "--no-browser"}, stdin)
	exit, err := (executor.Local{StderrLimit: 4096}).Run(ctx, cmd, func(r io.Reader) {
		readAuthURL(r, func(authURL string) {
			p.publishURL(f, authURL)
		})
	})
	p.completeLogin(ctx, f, home, stage, exit, err)
}

func (p *Provider) publishURL(f *loginFlow, authURL string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if f.progress.Phase != credential.Pending || f.progress.Instruction != "" || !time.Now().Before(f.deadline) {
		return
	}
	instruction := fmt.Sprintf(
		"Open %s in your browser, sign in with Google, then paste the authorization code or callback URL below.",
		authURL,
	)
	f.publish(instruction)
}

func (p *Provider) completeLogin(ctx context.Context, f *loginFlow, home, stage string, exit executor.Exit, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		p.endLogin(f, credential.Expired, nil)
		return
	}
	if errors.Is(err, context.Canceled) {
		p.endLogin(f, credential.Cancelled, nil)
		return
	}
	if err != nil || exit.Code != 0 {
		p.endLogin(f, credential.Denied, nil)
		return
	}
	if _, err := stagedAccountSecrets(stage); err != nil || !p.accountStatus(ctx, stage) {
		p.endLogin(f, credential.Denied, nil)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if f.progress.Phase != credential.Pending || ctx.Err() != nil {
		return
	}
	if err := installStagedOAuth(stage, home); err != nil {
		f.finish(credential.Denied, credential.ErrStorage)
		return
	}
	f.finish(credential.Completed, nil)
}

func (p *Provider) endLogin(f *loginFlow, phase credential.Phase, err error) {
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

// readAuthURL extracts only the pinned CLI's official Google OAuth URL.
func readAuthURL(r io.Reader, publish func(string)) {
	lines := bufio.NewScanner(r)
	ansi := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	for lines.Scan() {
		line := strings.TrimSpace(ansi.ReplaceAllString(lines.Text(), ""))
		for field := range strings.FieldsSeq(line) {
			if validGoogleAuthURL(field) {
				publish(field)
				return
			}
		}
	}
}

func validGoogleAuthURL(raw string) bool {
	if strings.ContainsAny(raw, "<>\"'\r\n\x00") || !strings.HasPrefix(raw, "https://") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "accounts.google.com" || u.User != nil {
		return false
	}
	if !strings.HasPrefix(u.Path, "/o/oauth2/") {
		return false
	}
	return u.Query().Get("redirect_uri") == oauthCallbackURL
}
