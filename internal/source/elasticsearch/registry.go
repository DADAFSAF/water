package elasticsearch

import (
	"errors"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

// ErrUnconfigured indicates a binding whose resource is not registered.
var ErrUnconfigured = errors.New("configured Elasticsearch source unavailable")

type resource struct {
	Live         bool   `json:"live_paging,omitempty"`
	Dedicated    bool   `json:"dedicated,omitempty"`
	ProjectField string `json:"project_field,omitempty"`
	ProjectValue string `json:"project_value,omitempty"`
	Scope        string `json:"scope"`
	Source       string `json:"source_ref"`
	Resource     string `json:"resource_ref"`
	Version      string `json:"version"`
	URL          string `json:"url"`
	Index        string `json:"index"`
	APIKeyEnv    string `json:"api_key_env,omitempty"`
}
type registeredResource struct{ Source, Resource, Version string }

type resourceKey struct{ scope, source, resource, version string }

// Registry resolves physical resources registered by the operator.
type Registry struct {
	load              func() *Registry
	resources         map[resourceKey]Reader
	ambiguous         map[[2]string]bool
	conflictingFields map[string]bool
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

var indexName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// NewRegistry validates deployment resources once and installs read-only clients.
func NewRegistry(raw string) (*Registry, error) {
	var items []resource
	if !jsoncheck.Decode([]byte(raw), &items, jsoncheck.NonNull) || len(items) == 0 {
		return nil, errors.New("invalid Elasticsearch source registry")
	}
	out := &Registry{resources: make(map[resourceKey]Reader, len(items))}
	for _, item := range items {
		if err := out.add(item); err != nil {
			return nil, err
		}
	}
	if err := out.validateOwnership(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Registry) add(item resource) error {
	u, err := url.Parse(item.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || !indexName.MatchString(item.Index) {
		return errors.New("invalid Elasticsearch endpoint")
	}
	key := resourceKey{item.Scope, item.Source, item.Resource, item.Version}
	if !catalog.ValidRegistration(key.scope, key.source, key.resource, key.version) {
		return errors.New("missing Elasticsearch resource reference")
	}
	if _, exists := r.resources[key]; exists {
		return errors.New("duplicate Elasticsearch resource")
	}
	var credential string
	if item.APIKeyEnv != "" {
		credential = os.Getenv(item.APIKeyEnv)
		if credential == "" || strings.ContainsAny(credential, "\r\n") {
			return errors.New("invalid Elasticsearch API key configuration")
		}
	}
	u.Path = "/" + item.Index + "/_search"
	u.RawQuery = "allow_partial_search_results=false"
	if strings.TrimSpace(item.ProjectField) != item.ProjectField || strings.TrimSpace(item.ProjectValue) != item.ProjectValue || item.Dedicated && (item.ProjectField != "" || item.ProjectValue != "") || item.ProjectValue != "" && item.ProjectField == "" {
		return errors.New("invalid Elasticsearch project mapping")
	}
	value := item.ProjectValue
	if value == "" {
		value = item.Scope
	}
	u.Host = strings.ToLower(u.Host)
	var sessions *pitSessions
	if !item.Live {
		sessions = &pitSessions{base: u.Scheme + "://" + u.Host, index: item.Index, entries: make(map[string]pitState)}
	}
	r.resources[key] = Reader{pit: sessions, registration: registeredResource{item.Source, item.Resource, item.Version},
		dedicated: item.Dedicated, projectField: item.ProjectField, projectValue: value, endpoint: u.String(), project: item.Scope, client: readClient(), credential: credential}
	return nil
}

func (r *Registry) validateOwnership() error {
	type owner struct {
		scope, field string
		dedicated    bool
	}
	byIndex := map[string]owner{}
	byValue := map[[2]string]string{}
	r.ambiguous = map[[2]string]bool{}
	r.conflictingFields = map[string]bool{}
	for _, v := range r.resources {
		if previous, ok := byIndex[v.endpoint]; ok {
			if previous.dedicated != v.dedicated || v.dedicated && previous.scope != v.project {
				return errors.New("conflicting Elasticsearch index ownership")
			}
			// Disagreement on a shared field makes the whole index ambiguous.
			// Independent indices can still resolve their own project mappings.
			if previous.field != v.projectField {
				r.conflictingFields[v.endpoint] = true
			}
		}
		byIndex[v.endpoint] = owner{v.project, v.projectField, v.dedicated}
		key := [2]string{v.endpoint, v.projectValue}
		if previous, ok := byValue[key]; ok && previous != v.project {
			r.ambiguous[key] = true
		}
		byValue[key] = v.project
	}
	return nil
}

// Resolve requires the full published scope and binds the declared field mapping.
func (r *Registry) Resolve(project string, b catalog.DatasetBinding) (source.ObservationReader, error) {
	r = r.resolved()
	if b.Adapter != "elasticsearch" || b.Validate() != nil {
		return nil, catalog.ErrInvalidBinding
	}
	reader, ok := r.resource(resourceKey{project, b.Source, b.Resource, b.Version})
	if !ok {
		return nil, ErrUnconfigured
	}
	if r.conflictingFields[reader.endpoint] || r.ambiguous[[2]string{reader.endpoint, reader.projectValue}] {
		return nil, catalog.ErrProjectMapping
	}
	f := b.Fields
	column := f["project_id"]
	serviceName := column == "service.name" || strings.HasPrefix(column, "service.name.")
	if reader.dedicated != (column == catalog.DedicatedScope) || reader.projectField != "" && column != reader.projectField || serviceName && reader.projectField == "" {
		return nil, catalog.ErrProjectMapping
	}
	reader.fields = fields{Project: f["project_id"], Object: f["object_id"], Record: f["record_id"], Occurred: f["occurred_at_us"], Available: f["available_at_us"], Revision: f["revision"], Message: f["message"], Module: f["module_id"], Endpoint: f["endpoint_id"], EndpointName: f["endpoint_name"]}
	names := []string{reader.fields.Project, reader.fields.Object, reader.fields.Record, reader.fields.Occurred, reader.fields.Available, reader.fields.Revision}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || seen[name] {
			return nil, catalog.ErrInvalidBinding
		}
		seen[name] = true
	}
	return reader, nil
}

func (r *Registry) resource(key resourceKey) (Reader, bool) {
	if r == nil {
		return Reader{}, false
	}
	v, ok := r.resources[key]
	return v, ok
}
