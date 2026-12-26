package catalog

import (
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

// ErrDirectoryNotFound covers absent records and records outside the requested project.
var ErrDirectoryNotFound = errors.New("directory record not found")

// ErrDirectoryPeriod marks an endpoint interval outside its module lifetime.
var ErrDirectoryPeriod = errors.New("endpoint period outside module")

// Period is the effective interval of a directory record.
type Period struct {
	From time.Time
	To   *time.Time
}

// Module belongs to an Infra project identified by its original project ID.
type Module struct {
	ID              int64
	ProjectID, Name string
	Period
}

// ErrEndpointType indicates an unavailable type version or mismatched attributes.
var ErrEndpointType = errors.New("invalid endpoint type publication or attributes")

// Endpoint describes an observed interface. Its method and path are descriptive metadata.
type Endpoint struct {
	TypePublication                 string
	Attributes                      semantic.Attributes
	ID, ModuleID                    int64
	Name, Description, Method, Path string
	Period
}
