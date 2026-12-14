package environments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	fileStoreVersion  = 1
	fileStoreDataName = "environments.json"
	fileStoreLockName = "store.lock"
	fileLockRetryWait = 10 * time.Millisecond
)

type fileEnvelope struct {
	Version  int      `json:"version"`
	Snapshot Snapshot `json:"snapshot"`
}

// FileStore persists resource metadata snapshots as one atomic JSON file inside
// a private local directory. It serializes concurrent readers and writers in
// process and across processes with an advisory flock. Use a local filesystem
// that supports flock, atomic rename and fsync.
type FileStore struct {
	dir string
	sem chan struct{}
}

// OpenFileStore creates directory if needed and verifies any existing snapshot
// without modifying corrupt data. The caller must keep directory private.
func OpenFileStore(ctx context.Context, directory string) (*FileStore, error) {
	if directory == "" {
		return nil, fmt.Errorf("%w: store directory is required", ErrInvalid)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}

	s := &FileStore{
		dir: directory,
		sem: make(chan struct{}, 1),
	}
	if _, err := s.Read(ctx); err != nil {
		return nil, err
	}

	return s, nil
}

// Read returns an isolated snapshot loaded under the store lock.
func (s *FileStore) Read(ctx context.Context) (Snapshot, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer unlock()

	return s.load()
}

// Update runs fn against an isolated snapshot and commits successful updates
// atomically with fsync and rename. Failed callbacks leave disk state unchanged.
func (s *FileStore) Update(ctx context.Context, fn func(*Snapshot) error) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	snap, err := s.load()
	if err != nil {
		return err
	}
	if err = fn(&snap); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}

	return s.commit(ctx, snap)
}

func (s *FileStore) lock(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	lockFile, err := s.acquireFlock(ctx)
	if err != nil {
		<-s.sem
		return nil, err
	}

	return func() {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
		<-s.sem
	}, nil
}

func (s *FileStore) acquireFlock(ctx context.Context) (*os.File, error) {
	path := filepath.Join(s.dir, fileStoreLockName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // operator-owned store directory
	if err != nil {
		return nil, err
	}

	for {
		if err = ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}

		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = file.Close()
			return nil, err
		}

		timer := time.NewTimer(fileLockRetryWait)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *FileStore) load() (Snapshot, error) {
	path := filepath.Join(s.dir, fileStoreDataName)
	raw, err := os.ReadFile(path) //nolint:gosec // fixed filename in operator-owned store directory
	if errors.Is(err, os.ErrNotExist) {
		return Snapshot{Resources: map[string]Record{}}, nil
	}
	if err != nil {
		return Snapshot{}, err
	}

	var env fileEnvelope
	if err = json.Unmarshal(raw, &env); err != nil {
		return Snapshot{}, fmt.Errorf("environments: invalid store file: %w", err)
	}
	if env.Version != fileStoreVersion || env.Snapshot.Resources == nil {
		return Snapshot{}, errors.New("environments: unsupported store file version or state")
	}

	return cloneSnapshot(env.Snapshot), nil
}

func (s *FileStore) commit(ctx context.Context, snap Snapshot) error {
	if snap.Resources == nil {
		snap.Resources = map[string]Record{}
	}

	raw, err := json.Marshal(fileEnvelope{
		Version:  fileStoreVersion,
		Snapshot: cloneSnapshot(snap),
	})
	if err != nil {
		return err
	}

	tempPath, err := writeSyncedTemp(s.dir, raw)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tempPath) }()

	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Rename(tempPath, filepath.Join(s.dir, fileStoreDataName)); err != nil {
		return err
	}

	return syncDir(s.dir)
}

func writeSyncedTemp(dir string, raw []byte) (string, error) {
	temp, err := os.CreateTemp(dir, ".environments-*")
	if err != nil {
		return "", err
	}

	tempPath := temp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = temp.Close()
			_ = os.Remove(tempPath)
		}
	}()

	if _, err = temp.Write(raw); err != nil {
		return "", err
	}
	if err = temp.Sync(); err != nil {
		return "", err
	}
	if err = temp.Close(); err != nil {
		return "", err
	}

	cleanup = false
	return tempPath, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // operator-owned store directory
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()

	return d.Sync()
}
