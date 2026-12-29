package registry

import (
	"encoding/json"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/postgres"
)

// HTTP binds service, path and contract to the exact project registration.
func HTTP(r *httpobs.Registry) Adapter {
	declared := func(project string, b catalog.SourceBinding) (source.ObservationReader, error) {
		h, err := b.HTTP()
		if err != nil {
			return nil, err
		}
		return r.Resolve(project, h)
	}
	base := func(project string, b catalog.SourceBinding) (source.ObservationReader, string, error) {
		h, err := b.HTTP()
		if err != nil {
			return nil, "", err
		}
		h.MemberSum, h.Analysis = nil, nil
		reader, err := r.Resolve(project, h)
		if hReader, ok := reader.(*httpobs.Reader); ok && hReader.SnapshotOnly() {
			return nil, "", source.ErrObservationUnsupported
		}
		key := h.Path
		if h.Projection != nil {
			if h.Projection.Operation != "observations" {
				return nil, "", source.ErrObservationUnsupported
			}
			data, e := json.Marshal(h.Projection)
			if e != nil {
				return nil, "", e
			}
			key += "\x00" + string(data)
		}
		return reader, key, err
	}
	resolve := func(project string, b catalog.SourceBinding) (source.ObservationReader, error) {
		reader, _, err := base(project, b)
		return reader, err
	}
	return Adapter{Name: "http", Observation: resolve, Elapsed: base, declared: declared, Snapshot: func(project string, b catalog.SourceBinding, history bool) (source.SnapshotReader, error) {
		h, err := b.HTTP()
		if err != nil {
			return nil, err
		}
		if h.Projection != nil && h.Projection.Operation != "snapshot" {
			return nil, source.ErrSnapshotUnsupported
		}
		h.MemberSum, h.Analysis = nil, nil
		raw, err := r.Resolve(project, h)
		if err != nil {
			return nil, err
		}
		reader, ok := raw.(*httpobs.Reader)
		if !ok {
			return nil, source.ErrSnapshotUnsupported
		}
		return reader, reader.CheckSnapshot(history)
	}}
}

// Elasticsearch resolves only registered indices with the published field mapping.
func Elasticsearch(r *elasticsearch.Registry) Adapter {
	return Adapter{Name: "elasticsearch", Observation: func(project string, b catalog.SourceBinding) (source.ObservationReader, error) {
		d, err := b.DatasetBinding()
		if err != nil {
			return nil, err
		}
		return r.Resolve(project, d)
	}}
}

// Postgres verifies templates at publication, keeping plan generation off count reads.
func Postgres(r *postgres.CountRegistry) Adapter {
	return Adapter{Name: "postgres", Elapsed: func(project string, b catalog.SourceBinding) (source.ObservationReader, string, error) {
		d, err := b.DatasetBinding()
		if err != nil {
			return nil, "", err
		}
		if code, field := d.ElapsedIssue(); code != "" {
			return nil, "", &Restriction{Code: code, Field: field}
		}
		reader, err := r.ResolveElapsed(project, d)
		return reader, "", err
	}, Aggregate: func(project string, b catalog.SourceBinding) (source.AggregateReader, error) {
		d, err := b.DatasetBinding()
		if err != nil {
			return nil, err
		}
		return r.Resolve(project, d)
	}, CheckTemplates: func(project string, b catalog.SourceBinding) error {
		d, err := b.DatasetBinding()
		if err != nil || !d.HasTemplates() {
			return err
		}
		return r.ValidateTemplates(catalog.BoundDraft{Scope: project, Datasets: []catalog.DatasetBinding{d}})
	}}
}
