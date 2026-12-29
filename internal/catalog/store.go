package catalog

import (
	"context"
	"errors"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

// ErrConflict signals a stale revision or conflicting publication.
var ErrConflict = errors.New("draft or publication changed")

// ErrNoActivePublication means there is no release in the requested scope and time.
var ErrNoActivePublication = errors.New("no active publication")

// Change carries optimistic concurrency checks for a scope switch.
type Change struct {
	InterfaceError                      error `json:"-"` // request-scoped incompatibility, only applies to interface bindings
	Definition, Scope, Actor, RequestID string
	ExpectedPublication                 string // empty for the first release
	Revision                            int64
	RollbackTo                          string // version ID previously published in this scope
}

// Store manages lifecycle drafts and immutable publications.
type Store interface {
	Save(context.Context, string, string, []byte, int64) (string, error)
	Switch(context.Context, Change) (string, error)
	Read(context.Context, string, string) (semantic.Definition, error)
}
