package httpobs

import (
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/projection"
)

// ErrUnconfigured means no configured source implements the published binding.
var ErrUnconfigured = errors.New("published HTTP source is not configured")

type sourceKey struct{ scope, service, path, contract string }

type registration struct {
	Roles         map[string]string `json:"field_roles,omitempty"`
	Scope         string            `json:"scope"`
	Service       string            `json:"service"`
	URL           string            `json:"url"`
	Contract      string            `json:"contract"`
	Authoritative bool              `json:"authoritative"`
	Snapshots     string            `json:"snapshots"`
	MemberSums    bool              `json:"member_sums"`
	Analysis      bool              `json:"analysis"`
}

// Registry contains read-only endpoints configured by the service operator.
type Registry struct {
	load    func() *Registry
	readers map[sourceKey]*Reader
	tools   bool
}

// DeferredRegistry resolves trusted registrations only when this adapter is used.
func DeferredRegistry(load func() *Registry) *Registry {
	return &Registry{load: load}
}

func (r *Registry) resolved() *Registry {
	if r != nil && r.load != nil {
		return r.load()
	}
	return r
}

// NewRegistry validates the deployment allowlist and creates reusable readers.
func NewRegistry(config string) (*Registry, error) {
	var entries []registration
	if !jsoncheck.Decode([]byte(config), &entries, jsoncheck.NonNull) || len(entries) == 0 {
		return nil, errors.New("invalid HTTP source registry")
	}
	registry := &Registry{readers: make(map[sourceKey]*Reader, len(entries))}
	for _, entry := range entries {
		if err := registry.add(entry); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

func (r *Registry) add(e registration) error {
	if e.Snapshots != "" && e.Snapshots != "current" && e.Snapshots != "history" {
		return errors.New("invalid HTTP snapshot capability")
	}
	u, err := url.Parse(e.URL)
	if err != nil || u.RawPath != "" || u.ForceQuery || strings.HasPrefix(u.Path, ToolPath) {
		return errors.New("invalid HTTP source URL")
	}
	binding := catalog.HTTPBinding{Dataset: "validation", Service: e.Service, Path: u.Path, Contract: e.Contract}
	if err := (catalog.BoundDraft{Scope: e.Scope, HTTP: []catalog.HTTPBinding{binding}}).Validate(); err != nil {
		return err
	}
	key := sourceKey{e.Scope, e.Service, binding.Path, e.Contract}
	if _, ok := r.readers[key]; ok {
		return errors.New("duplicate HTTP source registration")
	}
	reader, err := New(e.URL, e.Authoritative, nil)
	if err != nil {
		return err
	}
	reader.roles = e.Roles
	reader.snapshots = e.Snapshots
	reader.memberSums = e.MemberSums
	reader.analysis = e.Analysis
	r.readers[key] = reader
	return nil
}

// Resolve matches the whole binding, including project, path and contract.
func (r *Registry) Resolve(scope string, b catalog.HTTPBinding) (source.ObservationReader, error) {
	r = r.resolved()
	if r == nil {
		return nil, ErrUnconfigured
	}
	reader := r.readers[sourceKey{scope, b.Service, b.Path, b.Contract}]
	if reader == nil || (b.Analysis != nil && !reader.analysis) || (b.MemberSum != nil && !reader.memberSums) {
		return nil, ErrUnconfigured
	}
	if b.Projection != nil {
		if err := reader.checkMapping(b); err != nil {
			return nil, err
		}
		if b.Projection.Operation == "snapshot" {
			if err := reader.CheckSnapshot(false); err != nil {
				return nil, err
			}
		}
		mapped := *reader
		// Retain the checked paths even if the caller later edits the draft.
		mapped.projection = &catalog.Projection{
			Operation: b.Projection.Operation, Records: slices.Clone(b.Projection.Records),
			Envelope: clonePaths(b.Projection.Envelope), Fields: clonePaths(b.Projection.Fields),
		}
		return &mapped, nil
	}
	return reader, nil
}

func (r *Reader) checkMapping(b catalog.HTTPBinding) error {
	if r.SnapshotOnly() && b.Projection.Operation != "snapshot" {
		return source.ErrObservationUnsupported
	}
	err := projection.CheckProjection(b.Projection, r.roles)
	var drift *source.FieldDrift
	if errors.As(err, &drift) {
		detail := *drift
		detail.Dataset = b.Dataset
		return &detail
	}
	return err
}

func clonePaths(paths map[string]catalog.KeyPath) map[string]catalog.KeyPath {
	out := make(map[string]catalog.KeyPath, len(paths))
	for role, path := range paths {
		out[role] = slices.Clone(path)
	}
	return out
}
