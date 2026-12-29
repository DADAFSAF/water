// Package registry selects a configured reader without accessing business records.
package registry

import (
	"errors"
	"fmt"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

// ErrAggregateUnsupported identifies a binding without a count reader.
var ErrAggregateUnsupported = errors.New("source does not support PostgreSQL counts")

// Adapter resolves the requested operation using only trusted registrations.
// CheckTemplates validates template plans for compatibility checks outside a publication transaction.
type Adapter struct {
	Name           string
	Observation    func(string, catalog.SourceBinding) (source.ObservationReader, error)
	Aggregate      func(string, catalog.SourceBinding) (source.AggregateReader, error)
	Elapsed        func(string, catalog.SourceBinding) (source.ObservationReader, string, error)
	Snapshot       func(string, catalog.SourceBinding, bool) (source.SnapshotReader, error)
	CheckTemplates func(string, catalog.SourceBinding) error
	// Optional declarations must all match on publication, but only the requested
	// operation may gate a read of an existing publication.
	declared func(string, catalog.SourceBinding) (source.ObservationReader, error)
}

// Registry is immutable after New. Each lookup is scoped to one request.
type Registry struct{ adapters map[string]Adapter }

// New rejects ambiguous registration before a server starts accepting requests.
func New(entries ...Adapter) (*Registry, error) {
	r := &Registry{adapters: make(map[string]Adapter, len(entries))}
	for _, a := range entries {
		if !catalog.ValidDataset(a.Name) || a.Observation == nil && a.Aggregate == nil && a.Snapshot == nil {
			return nil, errors.New("invalid source adapter registration")
		}
		if _, ok := r.adapters[a.Name]; ok {
			return nil, fmt.Errorf("duplicate source adapter %q", a.Name)
		}
		r.adapters[a.Name] = a
	}
	return r, nil
}

func (r *Registry) lookup(project string, b catalog.SourceBinding) (Adapter, error) {
	if !catalog.ValidDataset(project) {
		return Adapter{}, catalog.ErrProjectMapping
	}
	a, ok := r.adapters[b.Adapter]
	if !ok {
		return Adapter{}, catalog.ErrUnknownAdapter
	}
	if !catalog.ValidDataset(b.Dataset) || !catalog.ValidDataset(b.SourceRef) || !catalog.ValidDataset(b.Version) {
		return Adapter{}, catalog.ErrAdapterConfig
	}
	return a, nil
}

// Validate checks configuration and projected capabilities without reading the source.
func (r *Registry) Validate(project string, b catalog.SourceBinding) error {
	if err := r.ValidateRegistration(project, b); err != nil {
		return err
	}
	if check := r.adapters[b.Adapter].CheckTemplates; check != nil {
		return check(project, b)
	}
	return nil
}

// ValidateRegistration is used when the store separately checks all templates in the same transaction.
func (r *Registry) ValidateRegistration(project string, b catalog.SourceBinding) error {
	a, err := r.lookup(project, b)
	if err != nil {
		return err
	}
	if a.Observation != nil {
		_, err = a.resolveDeclared(project, b)
		return err
	}
	if a.Aggregate == nil {
		_, err = a.Snapshot(project, b, false)
		return err
	}
	_, err = a.Aggregate(project, b)
	return err
}

func (a Adapter) resolveDeclared(project string, b catalog.SourceBinding) (source.ObservationReader, error) {
	if a.declared != nil {
		return a.declared(project, b)
	}
	return a.Observation(project, b)
}

// ErrMemberUnsupported indicates a binding without a member reader.
var ErrMemberUnsupported = errors.New("member source unsupported")

// Members checks exactly the grant needed to read the published member snapshot.
func (r *Registry) Members(project string, h catalog.HTTPBinding) (source.MemberReader, error) {
	if h.MemberSum == nil {
		return nil, ErrMemberUnsupported
	}
	h.Analysis = nil
	reader, err := r.declaredReader(project, h)
	if err != nil {
		return nil, err
	}
	members, ok := reader.(source.MemberReader)
	if !ok {
		return nil, ErrMemberUnsupported
	}
	return members, nil
}

func (r *Registry) declaredReader(project string, h catalog.HTTPBinding) (source.ObservationReader, error) {
	b, err := h.SourceBinding()
	if err != nil {
		return nil, err
	}
	a, err := r.lookup(project, b)
	if err != nil {
		return nil, err
	}
	if a.Observation == nil {
		return nil, source.ErrObservationUnsupported
	}
	return a.resolveDeclared(project, b)
}

// Observation resolves a detail reader without probing a different protocol.
func (r *Registry) Observation(project string, b catalog.SourceBinding) (source.ObservationReader, error) {
	a, err := r.lookup(project, b)
	if err != nil {
		return nil, err
	}
	if a.Observation == nil {
		return nil, source.ErrObservationUnsupported
	}
	return a.Observation(project, b)
}

// Aggregate resolves a count reader without converting detail pages into totals.
func (r *Registry) Aggregate(project string, b catalog.SourceBinding) (source.AggregateReader, error) {
	a, err := r.lookup(project, b)
	if err != nil {
		return nil, err
	}
	if a.Aggregate == nil {
		return nil, ErrAggregateUnsupported
	}
	return a.Aggregate(project, b)
}
