package catalog

import (
	"encoding/json"
	"fmt"

	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/workflow"
)

// Binding failures retain ErrInvalidBinding for existing storage callers.
var (
	ErrUnknownAdapter   = fmt.Errorf("%w: unknown adapter", ErrInvalidBinding)
	ErrAdapterConfig    = fmt.Errorf("%w: invalid adapter configuration", ErrInvalidBinding)
	ErrDuplicateDataset = fmt.Errorf("%w: duplicate dataset", ErrInvalidBinding)
	ErrBindingIntegrity = fmt.Errorf("%w: published binding integrity check failed", ErrInvalidBinding)
)

// SourceBinding is an execution view only. Never hash it or persist it in a release.
type SourceBinding struct {
	Dataset, Adapter, SourceRef, Version string
	Config                               json.RawMessage
}

// PublishedSourceBinding keeps original evidence separate from converted configuration.
type PublishedSourceBinding struct {
	ID, Digest string
	SourceBinding
}

type httpConfig struct {
	Projection *Projection    `json:"projection,omitempty"`
	Path       string         `json:"path"`
	MemberSum  *MemberSumSpec `json:"member_sum,omitempty"`
	Analysis   *workflow.Plan `json:"analysis,omitempty"`
}

type datasetConfig struct {
	Resource string            `json:"resource_ref"`
	Fields   map[string]string `json:"fields"`
	Query    *QueryTemplate    `json:"query_template,omitempty"`
	Named    []NamedTemplate   `json:"query_templates,omitempty"`
}

// SourceBinding copies a legacy HTTP declaration into an owned execution view.
func (b HTTPBinding) SourceBinding() (SourceBinding, error) {
	return encodeBinding(SourceBinding{Dataset: b.Dataset, Adapter: "http", SourceRef: b.Service, Version: b.Contract}, httpConfig{b.Projection, b.Path, b.MemberSum, b.Analysis})
}

// SourceBinding copies a legacy dataset without changing the released mapping.
func (b DatasetBinding) SourceBinding() (SourceBinding, error) {
	if b.Adapter == "http" || b.ConflictingTemplate() != "" {
		return SourceBinding{}, ErrAdapterConfig
	}
	return encodeBinding(SourceBinding{Dataset: b.Dataset, Adapter: b.Adapter, SourceRef: b.Source, Version: b.Version}, datasetConfig{b.Resource, b.Fields, b.Query, b.Named})
}

func encodeBinding(b SourceBinding, cfg any) (SourceBinding, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return SourceBinding{}, ErrAdapterConfig
	}
	b.Config = raw
	return b, nil
}

// HTTP decodes only HTTP settings and reapplies the original path and contract checks.
func (b SourceBinding) HTTP() (HTTPBinding, error) {
	var cfg httpConfig
	if b.Adapter != "http" || !jsoncheck.Decode(b.Config, &cfg, BindingNull) {
		return HTTPBinding{}, ErrAdapterConfig
	}
	h := HTTPBinding{Projection: cfg.Projection, Dataset: b.Dataset, Service: b.SourceRef, Contract: b.Version, Path: cfg.Path, MemberSum: cfg.MemberSum, Analysis: cfg.Analysis}
	if !h.Valid() {
		return HTTPBinding{}, ErrAdapterConfig
	}
	return h, nil
}

// DatasetBinding decodes a resource mapping. Even empty SQL settings are invalid for ES.
func (b SourceBinding) DatasetBinding() (DatasetBinding, error) {
	var cfg datasetConfig
	if !jsoncheck.Decode(b.Config, &cfg, jsoncheck.NonNull) {
		return DatasetBinding{}, ErrAdapterConfig
	}
	d := DatasetBinding{Dataset: b.Dataset, Adapter: b.Adapter, Source: b.SourceRef, Resource: cfg.Resource,
		DatasetMapping: DatasetMapping{Version: b.Version, Fields: cfg.Fields, Query: cfg.Query, Named: cfg.Named}}
	if d.Validate() != nil {
		return DatasetBinding{}, ErrAdapterConfig
	}
	return d, nil
}
