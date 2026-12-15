package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run-1")
	files := map[string][]byte{
		"settings.json":           []byte(`{"ok":true}`),
		".agents/mcp_config.json": []byte(`{"mcpServers":{}}`),
	}
	if err := writeFiles(dir, files); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %o, want 600", name, info.Mode().Perm())
		}
	}
	subInfo, err := os.Stat(filepath.Join(dir, ".agents"))
	if err != nil || subInfo.Mode().Perm() != 0o700 {
		t.Errorf(".agents mode = %v, %v", subInfo, err)
	}
}

func TestWriteFilesRejectsUnsafePaths(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "../escape", "a/../b", "/abs/file", "a//b", "dir/"} {
		if err := writeFiles(t.TempDir(), map[string][]byte{bad: []byte("x")}); !errors.Is(err, ErrInvalid) {
			t.Errorf("path %q: err = %v, want ErrInvalid", bad, err)
		}
	}
}
