package observation

import "time"

// Event records one revision and when it became available.
type Event struct {
	Object, ID, State   string
	Revision, Sequence  int
	Occurred            time.Time `json:"occurred_at"`
	Available           time.Time `json:"available_at"`
	Snapshot, Retracted bool
}

// Coverage identifies a half-open interval confirmed by the source.
type Coverage struct {
	Start, End time.Time
	Available  time.Time `json:"available_at"`
}
