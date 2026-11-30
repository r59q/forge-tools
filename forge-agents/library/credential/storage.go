package credential

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// component keeps caller-controlled names out of filesystem paths.
func component(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

func (r *Runtime) session(client, agent string) string {
	return filepath.Join(r.dir(client), "session-"+component(agent))
}

// RemoveSession releases a deleted agent's key-backed CLI home. Subscriber
// profiles have a separate lifecycle and can be shared by the owner's agents.
func (r *Runtime) RemoveSession(client, agent string) error {
	if err := os.RemoveAll(r.session(client, agent)); err != nil {
		return ErrStorage
	}
	return nil
}

func privateDir(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return ErrStorage
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return ErrStorage
	}
	return nil
}

// keyConfig records the default source independently of the secret. An empty
// key with Source Saved records an explicit removal.
type keyConfig struct {
	Source Source `json:"source"`
	Key    string `json:"key,omitempty"`
}

func readConfig(dir string) (keyConfig, error) {
	path := filepath.Join(dir, "key.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return keyConfig{Source: Environment}, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return keyConfig{}, ErrStorage
	}
	b, err := os.ReadFile(path) //nolint:gosec // fixed name in the operator's private directory.
	var config keyConfig
	if err != nil || json.Unmarshal(b, &config) != nil || config.Source != Environment && config.Source != Saved {
		return keyConfig{}, ErrStorage
	}
	return config, nil
}

func writeConfig(dir string, config keyConfig) error {
	f, err := os.CreateTemp(dir, ".key-*")
	if err != nil {
		return ErrStorage
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(config)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return ErrStorage
	}
	if os.Rename(f.Name(), filepath.Join(dir, "key.json")) != nil {
		return ErrStorage
	}
	return nil
}

// CheckDirectory rejects a run directory or workspace that contains private
// storage or is contained by it, including through a symlink.
func (r *Runtime) CheckDirectory(dir string) error {
	path, err := filepath.Abs(dir)
	if err != nil {
		return ErrStorage
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return ErrStorage
	}
	root, err := filepath.EvalSymlinks(r.root)
	if err != nil || within(root, path) || within(path, root) {
		return ErrStorage
	}
	return nil
}

func within(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}
