package catalog

import (
	"encoding/json"
	"errors"
)

// ErrPublicationUnconfirmed indicates a lost commit acknowledgement.
var ErrPublicationUnconfirmed = errors.New("publication commit unconfirmed")

// ReleaseFilter narrows activations to an optional audit request and cursor.
type ReleaseFilter struct {
	Before, RequestID string
	Limit             int
}

// Release identifies one activation. A rollback reuses a version under a new publication ID.
type Release struct {
	Publication string `json:"publication_id"`
	RequestID   string `json:"request_id,omitempty"`
	Version     string `json:"version_id"`
	Revision    int64  `json:"revision"`
	Active      bool   `json:"active"`
	Action      string `json:"action"`
	From        int64  `json:"effective_from_us"`
}

// ReleaseSnapshot contains the persisted declaration and its immutable dependencies.
type ReleaseSnapshot struct {
	Release
	BoundDraft
	Declaration json.RawMessage `json:"declaration"`
}
