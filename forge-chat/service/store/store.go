// Package store persists chat presentation metadata.
package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
	"github.com/r59q/forge-tools/forge-chat/service/machines"
	"google.golang.org/protobuf/encoding/protojson"
)

// ErrInvalid means the chat ID or display preferences are invalid.
var ErrInvalid = errors.New("invalid chat metadata")

// Store protects reads and updates to metadata within one process.
type Store struct {
	root *os.Root
	mu   sync.Mutex
}

// Open opens a dedicated directory for a single forge-chat instance.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create metadata directory: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open metadata directory: %w", err)
	}
	return &Store{root: root}, nil
}

// Close closes the metadata directory.
func (s *Store) Close() error {
	return s.root.Close()
}

// List returns saved metadata for the configured Agents upstream in chat ID order.
func (s *Store) List(ctx context.Context) ([]*pb.ChatMetadata, error) {
	return s.ListMachine(ctx, machines.DefaultID)
}

// ListMachine returns one machine's records. An omitted ID selects the configured upstream.
func (s *Store) ListMachine(ctx context.Context, machine string) ([]*pb.ChatMetadata, error) {
	if machine != "" && !machines.ValidID(machine) {
		return nil, ErrInvalid
	}
	prefix := machinePrefix(machine)
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("list metadata: %w", err)
	}
	var chats []*pb.ChatMetadata
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name, scoped := strings.CutPrefix(entry.Name(), prefix)
		id, ok := strings.CutSuffix(name, ".json")
		if !scoped || !ok || !ValidID(id) || !entry.Type().IsRegular() {
			continue
		}
		record, err := s.read(machine, id)
		if err != nil {
			return nil, err
		}
		chats = append(chats, record)
	}
	return chats, nil
}

// Patch merges the supplied fields with the current metadata.
func (s *Store) Patch(ctx context.Context, req *pb.UpdateChatMetadataRequest) (*pb.ChatMetadata, error) {
	if !validPatch(req) {
		return nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	id := req.GetId()
	record, err := s.read(req.GetMachineId(), id)
	if err != nil {
		return nil, err
	}
	if req.Archived != nil {
		record.Archived = req.GetArchived()
	}
	if req.Links != nil {
		record.Links = &pb.ChatLinks{Ids: slices.Clone(req.GetLinks().GetIds())}
	}
	if req.IslandPosition != nil {
		position := req.GetIslandPosition()
		record.IslandPosition = &pb.IslandPosition{X: position.GetX(), Y: position.GetY(), Z: position.GetZ()}
	}
	return record, s.write(record)
}

// A dot cannot occur in either ID. The empty prefix preserves legacy filenames.
func machinePrefix(machine string) string {
	if machine == "" || machine == machines.DefaultID {
		return ""
	}
	return machine + "."
}

func (s *Store) read(machine, id string) (*pb.ChatMetadata, error) {
	prefix := machinePrefix(machine)
	data, err := s.root.ReadFile(prefix + id + ".json")
	if errors.Is(err, fs.ErrNotExist) {
		record := &pb.ChatMetadata{Id: id}
		if prefix != "" {
			record.MachineId = &machine
		}
		return record, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read metadata: %w", err)
	}
	record := &pb.ChatMetadata{}
	if err := protojson.Unmarshal(data, record); err != nil {
		return nil, fmt.Errorf("decode metadata: %w", err)
	}
	if record.GetId() != id || machinePrefix(record.GetMachineId()) != prefix {
		return nil, errors.New("chat metadata ID mismatch")
	}
	return record, nil
}

func (s *Store) write(record *pb.ChatMetadata) error {
	data, err := protojson.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode metadata: %w", err)
	}
	// The store mutex serializes use of the temporary file. Only complete
	// records replace the previous version.
	key := machinePrefix(record.GetMachineId()) + record.GetId()
	name := "." + key + ".tmp"
	f, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		if removeErr := s.root.Remove(name); removeErr != nil {
			return fmt.Errorf("remove stale metadata write: %w", removeErr)
		}
		f, err = s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}
	if err != nil {
		return fmt.Errorf("open metadata write: %w", err)
	}
	defer func() { _ = s.root.Remove(name) }()
	_, writeErr := f.Write(data)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		return fmt.Errorf("save metadata: %w", err)
	}
	if err := s.root.Rename(name, key+".json"); err != nil {
		return fmt.Errorf("replace metadata: %w", err)
	}
	return nil
}
