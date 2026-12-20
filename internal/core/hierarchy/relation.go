// Package hierarchy resolves declared relationships at a fixed time and cutoff.
package hierarchy

import (
	"errors"
	"time"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/observation"
	"github.com/DADAFSAF/water/internal/core/semantic"
)

// Status describes the number of active records for one direction.
type Status string

// A missing required link and conflicting assignments are distinct gaps.
const (
	Valid    Status = "valid"
	Missing  Status = "missing"
	Conflict Status = "conflict"
)

// Match preserves forward-oriented evidence even for inverse queries.
// Opposite holds bounds violations on the other end, keyed by evidence index.
type Match struct {
	Status   Status
	Links    []observation.Link
	Opposite map[int]Status
}

// Usable reports whether both ends permit the requested traversal.
func (m Match) Usable() bool { return m.Status == Valid && len(m.Opposite) == 0 }

type edge struct {
	link  observation.Link
	other string
}

type side struct {
	rule  semantic.Direction
	edges map[string][]edge
}

func newSide(d semantic.Direction) side {
	if d.Max != nil {
		n := *d.Max
		d.Max = &n
	}
	return side{rule: d, edges: make(map[string][]edge)}
}

func (s side) status(key string) Status {
	n := len(s.edges[key])
	if n < s.rule.Min {
		return Missing
	}
	if s.rule.Max != nil && n > *s.rule.Max {
		return Conflict
	}
	return Valid
}

func (s side) key(ref model.ObjectRef) (string, error) {
	if ref.Namespace != s.rule.Namespace || ref.TypeCode != s.rule.TypeCode {
		return "", errors.New("unexpected relation endpoint")
	}
	return ref.Index()
}

// Index is an immutable two-way view. Construct it with Build.
type Index struct {
	forward, inverse side
}

// Build indexes both directions from the same visible revisions.
func Build(r semantic.Relation, at, cutoff time.Time, rows []observation.Link) (Index, error) {
	if err := r.Validate(); err != nil {
		return Index{}, err
	}
	links, err := observation.ActiveLinks(r.Forward.Name, at, cutoff, rows)
	if err != nil {
		return Index{}, err
	}
	idx := Index{newSide(r.Forward), newSide(r.Inverse)}
	for _, l := range links {
		from, err := idx.forward.key(l.Subject)
		if err != nil {
			return Index{}, err
		}
		to, err := idx.inverse.key(*l.Target)
		if err != nil {
			return Index{}, err
		}
		idx.forward.edges[from] = append(idx.forward.edges[from], edge{l, to})
		idx.inverse.edges[to] = append(idx.inverse.edges[to], edge{l, from})
	}
	return idx, nil
}

// Lookup checks the queried object even when it has no matching records.
// Returned links are independent snapshots and may be modified by the caller.
func (idx Index) Lookup(direction string, ref model.ObjectRef) (Match, error) {
	here, there := idx.forward, idx.inverse
	switch direction {
	case idx.forward.rule.Name:
	case idx.inverse.rule.Name:
		here, there = there, here
	default:
		return Match{}, errors.New("undeclared relation direction")
	}
	key, err := here.key(ref)
	if err != nil {
		return Match{}, err
	}
	m := Match{Status: here.status(key), Opposite: make(map[int]Status)}
	for i, e := range here.edges[key] {
		m.Links = append(m.Links, e.link.Clone())
		if status := there.status(e.other); status != Valid {
			m.Opposite[i] = status
		}
	}
	return m, nil
}
