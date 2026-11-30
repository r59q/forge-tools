package credential

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// component keeps caller-controlled names out of filesystem paths.
func component(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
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

// savedKey distinguishes never configured from explicitly removed (empty file).
func savedKey(dir string) (string, bool, error) {
	path := filepath.Join(dir, "key")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return "", false, ErrStorage
	}
	b, err := os.ReadFile(path) //nolint:gosec // fixed name in the operator's private directory.
	if err != nil {
		return "", false, ErrStorage
	}
	return string(b), true, nil
}

func replaceKey(dir, value string) error {
	f, err := os.CreateTemp(dir, ".key-*")
	if err != nil {
		return ErrStorage
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(value)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return ErrStorage
	}
	if os.Rename(f.Name(), filepath.Join(dir, "key")) != nil {
		return ErrStorage
	}
	return nil
}
