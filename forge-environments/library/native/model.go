// Package native manages forge-owned repository environments, such as
// GitHub deployment environments, through forge-connector sessions.
//
// Native environments are deployment targets recorded by a forge. They are
// distinct from rented compute managed by package environments, and no
// action here starts, stops or deletes a machine.
package native

import (
	"errors"
	"time"

	"github.com/r59q/forge-tools/forge-core/forgeapi/forgeauth"
)

var (
	// ErrInvalid means a request or source is malformed.
	ErrInvalid = errors.New("native: invalid argument")
	// ErrUnknownSource means a source ID is not configured.
	ErrUnknownSource = errors.New("native: unknown source")
	// ErrUnsupported means the forge has no native API for the action.
	ErrUnsupported = errors.New("native: unsupported operation")
	// ErrNotFound means the environment or repository does not exist or is hidden.
	ErrNotFound = errors.New("native: not found")
	// ErrExists means an environment with the same name already exists.
	ErrExists = errors.New("native: already exists")
	// ErrTooLarge means a listing exceeds MaxEnvironments.
	ErrTooLarge = errors.New("native: limit exceeded")
)

// MaxEnvironments caps how many environments List returns.
const MaxEnvironments = 1000

// MaxNameLength caps environment names, as GitHub does.
const MaxNameLength = 255

// Source is a connection supplied by forge-connector.
type Source struct {
	// ID is the connection ID.
	ID string
	// Session supplies authenticated forge API requests.
	Session *forgeauth.Session
}

// Capabilities reports which native actions a source implements.
// Permissions and repository plans may still deny a supported action.
type Capabilities struct {
	// List reports support for discovering environments.
	List bool
	// Get reports support for looking up one environment by name.
	Get bool
	// Create reports support for creating an environment.
	Create bool
	// Delete reports support for deleting an environment.
	Delete bool
	// Stop reports support for a native stop action.
	Stop bool
	// Restart reports support for a native restart action.
	Restart bool
}

// SourceInfo identifies a source without exposing its session.
type SourceInfo struct {
	// ID is the connection ID.
	ID string
	// Kind identifies the forge implementation.
	Kind forgeauth.Kind
	// Capabilities reports the implemented native actions.
	Capabilities Capabilities
}

// RepositoryRef identifies a repository on one source.
type RepositoryRef struct {
	// Source is the required connection ID.
	Source string
	// Repository is an unencoded full repository path, such as "owner/name".
	Repository string
}

// Ref identifies a native environment by name within a repository.
type Ref struct {
	// RepositoryRef identifies the source and repository.
	RepositoryRef
	// Name is the unencoded environment name. It may contain slashes.
	Name string
}

// Environment is a native forge environment.
type Environment struct {
	// Ref identifies the environment. Name is the forge's spelling.
	Ref
	// ID is the forge's native environment ID.
	ID string
	// State is the forge's native state, empty when the forge has none.
	State string
	// URL is the environment's web page on the forge.
	URL string
	// CreatedAt is when the forge created the environment, if known.
	CreatedAt time.Time
	// UpdatedAt is when the forge last changed the environment, if known.
	UpdatedAt time.Time
}
