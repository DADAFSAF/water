package catalog

import "encoding/json"

// Release identifies one activation. A rollback reuses a version under a new publication ID.
type Release struct {
	Publication string `json:"publication_id"`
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
