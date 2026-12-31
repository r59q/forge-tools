package climanager

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (m *Manager) runUpdate(client string) {
	m.mu.Lock()
	e := m.entries[client]
	if e == nil {
		m.mu.Unlock()
		return
	}
	spec := e.spec
	activeBin := e.activePath
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(m.lifetime, updateTimeout)
	defer cancel()

	var (
		installedPath string
		newVersion    string
		err           error
	)
	if spec.selfUpdate {
		installedPath, newVersion, err = m.updateSelfBinary(ctx, client, activeBin)
	} else {
		installedPath, newVersion, err = m.updateNPMPackage(ctx, client, spec.npmPackage)
	}

	var notify func(string)
	m.mu.Lock()
	if cur := m.entries[client]; cur != nil {
		cur.updating = false
		if err != nil {
			cur.lastError = safeUpdateError(client, err)
		} else if swapErr := atomicSymlink(installedPath, cur.linkPath); swapErr != nil {
			cur.lastError = "Could not activate updated CLI binary."
		} else {
			cur.activePath = installedPath
			cur.managed = true
			cur.version = newVersion
			cur.probed = true
			cur.lastError = ""
			notify = m.onUpdated
		}
	}
	m.mu.Unlock()

	if err == nil {
		m.pruneOldVersions(client, installedPath)
		if notify != nil {
			notify(client)
		}
	}
}

func (m *Manager) updateNPMPackage(ctx context.Context, client, pkg string) (string, string, error) {
	staging, err := os.MkdirTemp(m.rootDir, "stage-"+client+"-*")
	if err != nil {
		return "", "", errors.New("could not prepare staging directory")
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()

	prefixDir := filepath.Join(staging, "pkg")
	homeDir := filepath.Join(staging, "home")
	cacheDir := filepath.Join(staging, "cache")
	for _, dir := range []string{prefixDir, homeDir, cacheDir} {
		if err := os.MkdirAll(dir, dirMode); err != nil {
			return "", "", errors.New("could not create staging directories")
		}
	}

	args := []string{
		"install", "--prefix", prefixDir,
		"--no-fund", "--no-audit", "--no-update-notifier",
		pkg + "@latest",
	}
	env := append(slices.Clone(m.env), "HOME="+homeDir, "npm_config_cache="+cacheDir)
	if out, err := runCommand(ctx, m.npmPath, args, env); err != nil {
		return "", "", classifyOutputError(out, "npm install failed")
	}

	stagedBin := filepath.Join(prefixDir, "node_modules", ".bin", client)
	ver := m.probeVersion(ctx, stagedBin)
	if ver == "" {
		return "", "", errors.New("updated binary did not report a valid version")
	}

	finalDir := filepath.Join(m.versionsDir, versionDirName(client))
	if err := os.Rename(prefixDir, finalDir); err != nil {
		return "", "", errors.New("could not finalize updated package")
	}
	_ = os.RemoveAll(staging)
	cleanup = false
	return filepath.Join(finalDir, "node_modules", ".bin", client), ver, nil
}

func (m *Manager) updateSelfBinary(ctx context.Context, client, activeLink string) (string, string, error) {
	staging, err := os.MkdirTemp(m.rootDir, "stage-"+client+"-*")
	if err != nil {
		return "", "", errors.New("could not prepare staging directory")
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()

	binDir := filepath.Join(staging, "bin")
	homeDir := filepath.Join(staging, "home")
	for _, dir := range []string{binDir, homeDir} {
		if err := os.MkdirAll(dir, dirMode); err != nil {
			return "", "", errors.New("could not create staging directories")
		}
	}

	stagedBin := filepath.Join(binDir, client)
	if err := copyExecutable(activeLink, stagedBin); err != nil {
		return "", "", errors.New("could not stage current binary for update")
	}
	env := append(slices.Clone(m.env), "HOME="+homeDir)
	if out, err := runCommand(ctx, stagedBin, []string{"update"}, env); err != nil {
		return "", "", classifyOutputError(out, "self-update failed")
	}

	ver := m.probeVersion(ctx, stagedBin)
	if ver == "" {
		return "", "", errors.New("updated binary did not report a valid version")
	}

	finalDir := filepath.Join(m.versionsDir, versionDirName(client))
	if err := os.Rename(binDir, finalDir); err != nil {
		return "", "", errors.New("could not finalize updated binary")
	}
	_ = os.RemoveAll(staging)
	cleanup = false
	return filepath.Join(finalDir, client), ver, nil
}

func (m *Manager) probeVersion(ctx context.Context, binary string) string {
	probeCtx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	home, err := os.MkdirTemp(m.rootDir, ".probe-*")
	if err != nil {
		return ""
	}
	defer func() { _ = os.RemoveAll(home) }()
	env := append(slices.Clone(m.env), "HOME="+home)
	out, err := runCommand(probeCtx, binary, []string{"--version"}, env)
	if err != nil {
		return ""
	}
	return parseVersion(out)
}

func (m *Manager) pruneOldVersions(client, activeBin string) {
	entries, err := os.ReadDir(m.versionsDir)
	if err != nil {
		return
	}
	prefix := client + "-"
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
			dirs = append(dirs, entry.Name())
		}
	}
	slices.Sort(dirs)
	keep := keepOldVersions + 1
	if len(dirs) <= keep {
		return
	}
	for _, name := range dirs[:len(dirs)-keep] {
		dir := filepath.Join(m.versionsDir, name)
		if strings.HasPrefix(activeBin, dir+string(filepath.Separator)) {
			continue
		}
		_ = os.RemoveAll(dir)
	}
}

func runCommand(ctx context.Context, binary string, args, env []string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...) //nolint:gosec // operator-configured CLI or npm binary with fixed args.
	cmd.Env = env
	var buf limitedBuffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

type limitedBuffer struct {
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remain := maxOutputBytes - b.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

func parseVersion(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	if match := semverPattern.FindString(cleaned); match != "" {
		if len(match) <= maxVersionLen {
			return match
		}
		return match[:maxVersionLen]
	}
	line, _, _ := strings.Cut(cleaned, "\n")
	line = strings.TrimSpace(line)
	if len(line) > maxVersionLen {
		line = line[:maxVersionLen]
	}
	return sanitizeMessage(line, maxVersionLen)
}

func classifyOutputError(output, fallback string) error {
	lower := strings.ToLower(output)
	switch {
	case strings.Contains(lower, "status 404") || strings.Contains(lower, "e404"):
		return errors.New("upstream release manifest or package was not found (HTTP 404)")
	case strings.Contains(lower, "enotfound") || strings.Contains(lower, "eai_again") ||
		strings.Contains(lower, "network") || strings.Contains(lower, "timeout"):
		return errors.New("network error reaching upstream registry")
	case strings.Contains(lower, "eacces") || strings.Contains(lower, "permission denied"):
		return errors.New("permission denied while installing update")
	case strings.Contains(lower, "enospc"):
		return errors.New("insufficient disk space for update")
	default:
		return errors.New(fallback)
	}
}

func safeUpdateError(client string, err error) string {
	msg := sanitizeMessage(err.Error(), maxErrorLen)
	if msg == "" {
		return fmt.Sprintf("Could not update %s.", client)
	}
	return fmt.Sprintf("Could not update %s: %s", client, msg)
}

func sanitizeMessage(s string, limit int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if len(cleaned) > limit {
		return strings.TrimSpace(cleaned[:limit])
	}
	return cleaned
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // copies the operator-resolved active CLI binary into private staging.
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fileMode) //nolint:gosec // private staging binary.
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func versionDirName(client string) string {
	return fmt.Sprintf("%s-%020d-%s", client, time.Now().UTC().UnixNano(), randomHex(4))
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
