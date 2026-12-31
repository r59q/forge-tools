// Package climanager inspects and updates installed agent CLIs inside a
// private data directory without mutating root-owned container paths.
package climanager

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	dirMode          = 0o700
	fileMode         = 0o700
	versionTimeout   = 5 * time.Second
	updateTimeout    = 5 * time.Minute
	maxOutputBytes   = 64 << 10
	maxVersionLen    = 64
	maxErrorLen      = 240
	keepOldVersions  = 1
	cliRootSubdir    = "cli"
	cliBinSubdir     = "bin"
	cliVersionSubdir = "versions"
)

var (
	// ErrUnknownClient means the requested client is not configured on this host.
	ErrUnknownClient = errors.New("unknown CLI client")
	// ErrUnsupported means runtime updates are unavailable for this client on this host.
	ErrUnsupported = errors.New("CLI update unavailable")
	// ErrBusy means an update for this client is already in progress.
	ErrBusy = errors.New("CLI update already in progress")

	semverPattern = regexp.MustCompile(`\b\d+\.\d+\.\d+(?:[-+][A-Za-z0-9._-]+)?\b`)
)

// Config configures a Manager over a durable private data directory.
type Config struct {
	// DataDir is the private forge-agents data directory (e.g. /agents-data).
	DataDir string
	// Bundled maps each enabled client name to its resolved image-bundled binary.
	Bundled map[string]string
	// Env supplies neutral environment variables (PATH, LANG, LC_ALL, TZ).
	Env []string
	// NPMPath optionally overrides the npm executable used for Node CLIs.
	NPMPath string
	// OnUpdated is called after a client binary is updated or reset.
	OnUpdated func(client string)
}

// ClientCLI describes the active CLI binary and update status for one client.
type ClientCLI struct {
	Client         string
	Version        string
	BundledVersion string
	Managed        bool
	Updating       bool
	CanUpdate      bool
	Error          string
}

type clientSpec struct {
	npmPackage string
	selfUpdate bool
}

func specFor(client string) (clientSpec, bool) {
	switch client {
	case "claude":
		return clientSpec{npmPackage: "@anthropic-ai/claude-code"}, true
	case "codex":
		return clientSpec{npmPackage: "@openai/codex"}, true
	case "gemini":
		return clientSpec{npmPackage: "@google/gemini-cli"}, true
	case "agy":
		return clientSpec{selfUpdate: true}, true
	default:
		return clientSpec{}, false
	}
}

type entry struct {
	spec           clientSpec
	bundledPath    string
	activePath     string
	linkPath       string
	version        string
	bundledVersion string
	managed        bool
	updating       bool
	lastError      string
	probed         bool
}

// Manager coordinates stable per-client symlinks, version probing, async
// updates, and rollback to image-bundled binaries.
type Manager struct {
	binDir      string
	versionsDir string
	rootDir     string
	npmPath     string
	env         []string

	lifetime context.Context //nolint:containedctx // async update jobs outlive trigger requests until Close.
	stop     context.CancelFunc
	wg       sync.WaitGroup

	mu        sync.Mutex
	entries   map[string]*entry
	order     []string
	onUpdated func(string)
}

// Open initializes managed CLI symlinks inside cfg.DataDir/cli. Existing valid
// managed overrides survive restarts; otherwise each symlink points to its
// bundled binary.
func Open(lifetime context.Context, cfg Config) (*Manager, error) {
	if cfg.DataDir == "" || len(cfg.Bundled) == 0 {
		return nil, errors.New("climanager: data directory and bundled clients are required")
	}
	root := filepath.Join(cfg.DataDir, cliRootSubdir)
	binDir := filepath.Join(root, cliBinSubdir)
	versionsDir := filepath.Join(root, cliVersionSubdir)
	for _, dir := range []string{root, binDir, versionsDir} {
		if err := os.MkdirAll(dir, dirMode); err != nil {
			return nil, err
		}
	}
	npmPath := cfg.NPMPath
	if npmPath == "" {
		if found, err := exec.LookPath("npm"); err == nil {
			npmPath = found
		}
	}
	ctx, stop := context.WithCancel(lifetime)
	m := &Manager{
		binDir:      binDir,
		versionsDir: versionsDir,
		rootDir:     root,
		npmPath:     npmPath,
		env:         slices.Clone(cfg.Env),
		lifetime:    ctx,
		stop:        stop,
		entries:     make(map[string]*entry, len(cfg.Bundled)),
		onUpdated:   cfg.OnUpdated,
	}
	for client, bundled := range cfg.Bundled {
		spec, ok := specFor(client)
		if !ok || bundled == "" {
			continue
		}
		link := filepath.Join(binDir, client)
		activePath, managed, err := initClientLink(link, bundled, versionsDir)
		if err != nil {
			stop()
			return nil, err
		}
		m.entries[client] = &entry{
			spec:        spec,
			bundledPath: bundled,
			activePath:  activePath,
			linkPath:    link,
			managed:     managed,
		}
		m.order = append(m.order, client)
	}
	slices.Sort(m.order)
	return m, nil
}

// Close cancels running updates and waits for background goroutines to finish.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.stop()
	m.wg.Wait()
}

// SetOnUpdated registers a callback invoked after a client binary changes.
func (m *Manager) SetOnUpdated(fn func(client string)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.onUpdated = fn
	m.mu.Unlock()
}

// BinaryPath returns the currently active executable path for client: the
// exact bundled binary when unmanaged, or the installed managed binary after update.
func (m *Manager) BinaryPath(client string) string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.entries[client]; e != nil {
		return e.activePath
	}
	return ""
}

// PathResolver returns a dynamic lookup function for client's active executable.
func (m *Manager) PathResolver(client string) func() string {
	return func() string {
		return m.BinaryPath(client)
	}
}

// List returns the current version and update status for every managed client.
func (m *Manager) List(ctx context.Context) []ClientCLI {
	m.ensureProbed(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ClientCLI, 0, len(m.order))
	for _, name := range m.order {
		out = append(out, m.snapshotLocked(name, m.entries[name]))
	}
	return out
}

// StartUpdate begins an asynchronous update for client and returns its status.
func (m *Manager) StartUpdate(ctx context.Context, client string) (ClientCLI, error) {
	m.ensureProbed(ctx)
	m.mu.Lock()
	e := m.entries[client]
	if e == nil {
		m.mu.Unlock()
		return ClientCLI{}, ErrUnknownClient
	}
	if !m.canUpdateSpec(e.spec) {
		m.mu.Unlock()
		return ClientCLI{}, ErrUnsupported
	}
	if e.updating {
		snap := m.snapshotLocked(client, e)
		m.mu.Unlock()
		return snap, nil
	}
	e.updating = true
	e.lastError = ""
	snap := m.snapshotLocked(client, e)
	m.mu.Unlock()

	m.wg.Go(func() { //nolint:contextcheck // update job runs on manager lifetime context, outliving the trigger RPC.
		m.runUpdate(client)
	})
	return snap, nil
}

// Reset reverts client back to its image-bundled binary.
func (m *Manager) Reset(ctx context.Context, client string) (ClientCLI, error) {
	m.ensureProbed(ctx)
	m.mu.Lock()
	e := m.entries[client]
	if e == nil {
		m.mu.Unlock()
		return ClientCLI{}, ErrUnknownClient
	}
	if e.updating {
		m.mu.Unlock()
		return ClientCLI{}, ErrBusy
	}
	if err := atomicSymlink(e.bundledPath, e.linkPath); err != nil {
		m.mu.Unlock()
		return ClientCLI{}, err
	}
	e.activePath = e.bundledPath
	e.managed = false
	e.lastError = ""
	if e.bundledVersion != "" {
		e.version = e.bundledVersion
	} else {
		e.probed = false
	}
	notify := m.onUpdated
	snap := m.snapshotLocked(client, e)
	m.mu.Unlock()

	if notify != nil {
		notify(client)
	}
	return snap, nil
}

func (m *Manager) canUpdateSpec(s clientSpec) bool {
	if s.selfUpdate {
		return true
	}
	return s.npmPackage != "" && m.npmPath != ""
}

func (m *Manager) snapshotLocked(client string, e *entry) ClientCLI {
	return ClientCLI{
		Client:         client,
		Version:        e.version,
		BundledVersion: e.bundledVersion,
		Managed:        e.managed,
		Updating:       e.updating,
		CanUpdate:      m.canUpdateSpec(e.spec),
		Error:          e.lastError,
	}
}

func (m *Manager) ensureProbed(ctx context.Context) {
	type probeTarget struct {
		name, activePath, bundledPath string
		managed                       bool
	}
	m.mu.Lock()
	var todo []probeTarget
	for _, name := range m.order {
		e := m.entries[name]
		if !e.probed {
			todo = append(todo, probeTarget{
				name: name, activePath: e.activePath, bundledPath: e.bundledPath, managed: e.managed,
			})
		}
	}
	m.mu.Unlock()
	if len(todo) == 0 {
		return
	}

	var wg sync.WaitGroup
	for _, item := range todo {
		wg.Go(func() {
			active := m.probeVersion(ctx, item.activePath)
			bundled := active
			if item.managed {
				bundled = m.probeVersion(ctx, item.bundledPath)
			}
			m.mu.Lock()
			if e := m.entries[item.name]; e != nil && !e.probed {
				e.version = active
				e.bundledVersion = bundled
				e.probed = true
			}
			m.mu.Unlock()
		})
	}
	wg.Wait()
}

func initClientLink(link, bundled, versionsDir string) (string, bool, error) {
	target, err := os.Readlink(link)
	if err == nil && isManagedTarget(target, versionsDir) {
		if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() {
			return target, true, nil
		}
	}
	if err := atomicSymlink(bundled, link); err != nil {
		return "", false, err
	}
	return bundled, false, nil
}

func isManagedTarget(target, versionsDir string) bool {
	rel, err := filepath.Rel(versionsDir, target)
	return err == nil && rel != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

func atomicSymlink(target, link string) error {
	tmp := link + ".tmp." + randomHex(8)
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
