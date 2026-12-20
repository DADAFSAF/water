package semantic

import (
	"errors"
	"strings"
)

// Direction names a traversal and bounds the active links per starting object.
// Max nil means unbounded. A non-nil zero forbids any links.
type Direction struct {
	Name      string
	Namespace string
	TypeCode  string
	Min       int
	Max       *int
}

// Relation declares a forward source and an inverse source (the forward target).
type Relation struct {
	Forward Direction
	Inverse Direction
}

// Validate checks both directions before resolving any observations.
func (r Relation) Validate() error {
	if r.Forward.Name == r.Inverse.Name {
		return errors.New("indistinguishable relationship directions")
	}
	for _, d := range []Direction{r.Forward, r.Inverse} {
		if strings.TrimSpace(d.Name) == "" || strings.TrimSpace(d.Namespace) == "" || strings.TrimSpace(d.TypeCode) == "" {
			return errors.New("incomplete relationship direction")
		}
		if d.Min < 0 || (d.Max != nil && *d.Max < d.Min) {
			return errors.New("invalid relationship bounds")
		}
	}
	return nil
}

func (r Relation) clone() Relation {
	if r.Forward.Max != nil {
		n := *r.Forward.Max
		r.Forward.Max = &n
	}
	if r.Inverse.Max != nil {
		n := *r.Inverse.Max
		r.Inverse.Max = &n
	}
	return r
}
