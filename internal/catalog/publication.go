package catalog

import "time"

// ElapsedPublication identifies a published elapsed-time definition in its project.
type ElapsedPublication struct {
	ID         string     `json:"publication_id"`
	Definition string     `json:"definition_id"`
	Code       string     `json:"code"`
	Version    int64      `json:"version"`
	From       time.Time  `json:"effective_from"`
	To         *time.Time `json:"effective_to,omitempty"`
}
