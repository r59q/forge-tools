package machines

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	pb "github.com/r59q/forge-tools/forge-chat/service/chatpb"
)

// DefaultName is the display name assigned when enabling the built-in server without a custom name.
const DefaultName = "Built-in server"

// EnableDefault registers or renames the deployment's built-in server as an active machine.
func (r *Registry) EnableDefault(ctx context.Context, name string) (*pb.Machine, error) {
	if strings.TrimSpace(name) == "" {
		name = DefaultName
	}
	valid, err := validateMachineName(name)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err = r.db.ExecContext(
		ctx,
		`INSERT INTO default_machine (id, name) VALUES (1, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name`,
		valid,
	)
	if err != nil {
		return nil, ErrStorage
	}
	return &pb.Machine{MachineId: DefaultID, Name: valid, State: "configured"}, nil
}

// DisableDefault removes the built-in server from the active machine list.
func (r *Registry) DisableDefault(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, err := r.db.ExecContext(ctx, "DELETE FROM default_machine WHERE id = 1")
	if err != nil {
		return ErrStorage
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return ErrStorage
	}
	if affected == 0 {
		return ErrUnavailable
	}
	return nil
}

// DefaultEnabled reports whether the operator has enabled the built-in server.
func (r *Registry) DefaultEnabled(ctx context.Context) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok, err := r.defaultMachineLocked(ctx)
	return ok, err
}

func (r *Registry) defaultMachineLocked(ctx context.Context) (*pb.Machine, bool, error) {
	var name string
	err := r.db.QueryRowContext(ctx, "SELECT name FROM default_machine WHERE id = 1").Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, ErrStorage
	}
	return &pb.Machine{MachineId: DefaultID, Name: name, State: "configured"}, true, nil
}

func validateMachineName(name string) (string, error) {
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrName
	}
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 80 {
		return "", ErrName
	}
	return name, nil
}
