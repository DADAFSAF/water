package catalog

// ProjectDraft is the draft revision and its current publication pointer.
type ProjectDraft struct {
	Definition        string `json:"definition_id"`
	Revision          int64  `json:"revision"`
	YAML              string `json:"yaml"`
	ActivePublication string `json:"active_publication,omitempty"`
	ActiveRevision    int64  `json:"active_revision,omitempty"`
	BoundDraft
}
