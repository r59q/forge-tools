package climanager

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitUntilIdle(t *testing.T, m *Manager, client string) ClientCLI {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, item := range m.List(t.Context()) {
			if item.Client == client && !item.Updating {
				return item
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s update to finish", client)
	return ClientCLI{}
}

func TestManagerUpdatesNPMAndSelfUpdateCLIsPersistsAndResets(t *testing.T) {
	bundledDir := t.TempDir()
	dataDir := t.TempDir()

	bundledCodex := writeScript(t, bundledDir, "codex", `echo "codex-cli 0.169.0"`)
	bundledAgy := writeScript(t, bundledDir, "agy", `
if [ "$1" = "update" ]; then
  cat > "$0" <<'EOF'
#!/bin/sh
echo "1.6.0"
EOF
  chmod 700 "$0"
  exit 0
fi
echo "1.5.31"
`)
	fakeNPM := writeScript(t, bundledDir, "npm", `
prefix=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--prefix" ]; then
    prefix="$2"
    shift 2
  else
    shift
  fi
done
mkdir -p "$prefix/node_modules/.bin"
cat > "$prefix/node_modules/.bin/codex" <<'EOF'
#!/bin/sh
echo "codex-cli 0.180.0"
EOF
chmod 700 "$prefix/node_modules/.bin/codex"
`)

	var updatedCount atomic.Int32
	m, err := Open(t.Context(), Config{
		DataDir:   dataDir,
		Bundled:   map[string]string{"codex": bundledCodex, "agy": bundledAgy},
		Env:       []string{"PATH=" + os.Getenv("PATH")},
		NPMPath:   fakeNPM,
		OnUpdated: func(string) { updatedCount.Add(1) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)

	initial := m.List(t.Context())
	if len(initial) != 2 || initial[0].Client != "agy" || initial[0].Version != "1.5.31" ||
		initial[1].Client != "codex" || initial[1].Version != "0.169.0" || initial[1].Managed {
		t.Fatalf("unexpected initial list: %+v", initial)
	}

	if snap, err := m.StartUpdate(t.Context(), "codex"); err != nil || !snap.Updating {
		t.Fatalf("StartUpdate(codex) = %+v, %v", snap, err)
	}
	afterCodex := waitUntilIdle(t, m, "codex")
	if !afterCodex.Managed || afterCodex.Version != "0.180.0" || afterCodex.BundledVersion != "0.169.0" || afterCodex.Error != "" {
		t.Fatalf("unexpected codex after update: %+v", afterCodex)
	}
	out, err := exec.CommandContext(t.Context(), m.BinaryPath("codex"), "--version").Output()
	if err != nil || !strings.Contains(string(out), "0.180.0") {
		t.Fatalf("BinaryPath(codex) output = %q, err = %v", out, err)
	}

	if _, err := m.StartUpdate(t.Context(), "agy"); err != nil {
		t.Fatalf("StartUpdate(agy) = %v", err)
	}
	afterAgy := waitUntilIdle(t, m, "agy")
	if !afterAgy.Managed || afterAgy.Version != "1.6.0" || afterAgy.BundledVersion != "1.5.31" || afterAgy.Error != "" {
		t.Fatalf("unexpected agy after update: %+v", afterAgy)
	}
	if updatedCount.Load() != 2 {
		t.Fatalf("OnUpdated count = %d, want 2", updatedCount.Load())
	}

	// Reopening preserves managed overrides across restarts.
	m2, err := Open(t.Context(), Config{
		DataDir: dataDir,
		Bundled: map[string]string{"codex": bundledCodex, "agy": bundledAgy},
		Env:     []string{"PATH=" + os.Getenv("PATH")},
		NPMPath: fakeNPM,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m2.Close)
	reopened := m2.List(t.Context())
	if reopened[0].Version != "1.6.0" || !reopened[0].Managed || reopened[1].Version != "0.180.0" || !reopened[1].Managed {
		t.Fatalf("reopened list lost managed overrides: %+v", reopened)
	}

	// Reset reverts to bundled binary cleanly.
	reset, err := m2.Reset(t.Context(), "codex")
	if err != nil || reset.Managed || reset.Version != "0.169.0" {
		t.Fatalf("Reset(codex) = %+v, %v", reset, err)
	}
}

func TestManagerPreservesActiveBinaryOnFailedUpdate(t *testing.T) {
	bundledDir := t.TempDir()
	dataDir := t.TempDir()
	bundledAgy := writeScript(t, bundledDir, "agy", `
if [ "$1" = "update" ]; then
  echo "Error: failed to fetch manifest: status 404" >&2
  exit 1
fi
echo "1.5.31"
`)

	m, err := Open(t.Context(), Config{
		DataDir: dataDir,
		Bundled: map[string]string{"agy": bundledAgy},
		Env:     []string{"PATH=" + os.Getenv("PATH")},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)

	if _, err := m.StartUpdate(t.Context(), "agy"); err != nil {
		t.Fatal(err)
	}
	after := waitUntilIdle(t, m, "agy")
	if after.Managed || after.Version != "1.5.31" || !strings.Contains(after.Error, "HTTP 404") {
		t.Fatalf("unexpected failed update state: %+v", after)
	}
}
