package catalog

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/workflow"
)

// ErrBindingNotFound covers a missing publication or dataset in this scope.
var ErrBindingNotFound = errors.New("published binding not found")

// ErrInvalidBinding covers malformed or ambiguous source configuration.
var ErrInvalidBinding = errors.New("invalid source binding")

// ErrInvalidProjectDraft indicates an invalid declaration or mismatched namespace.
var ErrInvalidProjectDraft = errors.New("invalid project draft")

// ErrProjectDraftNotFound covers missing drafts and drafts from another project.
var ErrProjectDraftNotFound = errors.New("project draft not found")

// HTTPBinding identifies the configured service, read-only resource and contract for one dataset.
type HTTPBinding struct {
	Projection *Projection    `json:"projection,omitempty"`
	Dataset    string         `json:"dataset"`
	Service    string         `json:"service"`
	Path       string         `json:"path"`
	Contract   string         `json:"contract"`
	MemberSum  *MemberSumSpec `json:"member_sum,omitempty"`
	Analysis   *workflow.Plan `json:"analysis,omitempty"`
}

// MemberSumSpec declares the one additive quantity provided by this HTTP dataset.
type MemberSumSpec struct {
	MemberKeys []string       `json:"member_keys,omitempty"`
	GroupKeys  []string       `json:"group_keys,omitempty"`
	Routing    *MemberRouting `json:"routing,omitempty"`
	Measure    string         `json:"measure"`
	Unit       string         `json:"unit"`
}

func (s *MemberSumSpec) valid() bool {
	return s == nil || (reference(s.Measure) && s.validPaths() && s.Unit != "" && strings.TrimSpace(s.Unit) == s.Unit && len(s.Unit) <= 256)
}

// BoundDraft supplies bindings for a draft in one project scope.
type BoundDraft struct {
	Scope    string           `json:"scope"`
	HTTP     []HTTPBinding    `json:"http"`
	Elapsed  *ElapsedSpec     `json:"elapsed,omitempty"`
	Datasets []DatasetBinding `json:"datasets,omitempty"`
}

// ElapsedSpec identifies the two datasets assigned to the elapsed-time operation.
type ElapsedSpec struct {
	Unit  string `json:"unit,omitempty"`
	Start string `json:"start_dataset"`
	End   string `json:"end_dataset"`
}

// OutputUnit preserves microseconds for declarations published before unit selection.
func (e ElapsedSpec) OutputUnit() string {
	if e.Unit == "" {
		return "us"
	}
	return e.Unit
}

func (e ElapsedSpec) valid(seen map[string]bool) bool {
	return e.Valid() && seen[e.Start] && seen[e.End]
}

// Valid checks the frozen roles and unit before resolving either source.
func (e ElapsedSpec) Valid() bool {
	_, err := model.ElapsedUS(0, 0, e.OutputUnit())
	return err == nil && e.Start != e.End && ValidDataset(e.Start) && ValidDataset(e.End)
}

// ErrElapsedNotFound indicates that the scoped publication has no elapsed-time declaration.
var ErrElapsedNotFound = errors.New("published elapsed declaration not found")

// Validate checks the shape of the binding and that each dataset selects one source.
func (d BoundDraft) Validate() error {
	total := len(d.HTTP) + len(d.Datasets)
	if !reference(d.Scope) || total == 0 || total > 64 || !d.validAnalysisSources() {
		return ErrInvalidBinding
	}
	seen := make(map[string]bool, total)
	for _, b := range d.HTTP {
		if seen[b.Dataset] {
			return ErrDuplicateDataset
		}
		if issue := b.Projection.issue(); issue != "" {
			return &ProjectionIssue{Dataset: b.Dataset, Field: "projection." + issue}
		}
		if !b.Valid() {
			return ErrAdapterConfig
		}
		seen[b.Dataset] = true
	}

	return d.validateDatasets(seen)
}

func (d BoundDraft) validateDatasets(seen map[string]bool) error {
	for _, b := range d.Datasets {
		if seen[b.Dataset] {
			return ErrDuplicateDataset
		}
		if err := b.Validate(); err != nil {
			return err
		}
		if e := d.Elapsed; e != nil && (b.Dataset == e.Start || b.Dataset == e.End) {
			if code, field := b.ElapsedIssue(); code != "" {
				return &ElapsedRestriction{Dataset: b.Dataset, Code: code, Field: field}
			}
		}
		seen[b.Dataset] = true
	}
	if e := d.Elapsed; e != nil && !e.valid(seen) {
		return ErrInvalidBinding
	}
	return nil
}

// Valid checks a single HTTP binding independently of its peer datasets.
func (b HTTPBinding) Valid() bool {
	u, err := url.ParseRequestURI(b.Path)
	return b.Projection.issue() == "" && (b.Projection == nil || b.Analysis == nil && b.MemberSum == nil) && b.Analysis.Valid() && b.MemberSum.valid() && reference(b.Service) && ValidDataset(b.Dataset) && reference(b.Contract) &&
		len(b.Path) <= 512 && err == nil && strings.HasPrefix(b.Path, "/") && !u.IsAbs() && u.Host == "" &&
		u.RawQuery == "" && !u.ForceQuery && u.Path == b.Path && path.Clean(b.Path) == b.Path &&
		!strings.ContainsAny(b.Path, "\\#%")
}

var bindingReference = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ValidDataset applies the same identifier rules at publication and query time.
func ValidDataset(value string) bool { return reference(value) }

func reference(value string) bool {
	return value != "." && value != ".." && bindingReference.MatchString(value)
}

// PublishedHTTPBinding includes the immutable identity and digest used for replay.
type PublishedHTTPBinding struct {
	ID     string
	Digest string
	HTTPBinding
}

func (d BoundDraft) validAnalysisSources() bool {
	sources := map[string]bool{}
	for _, b := range d.HTTP {
		sources[b.Dataset] = b.Analysis == nil
	}
	for _, b := range d.HTTP {
		if b.Analysis == nil {
			continue
		}
		for _, step := range b.Analysis.Steps {
			if len(b.Analysis.StateSources) > 0 && step.Authority != "" && step.Authority != b.Dataset && !slices.Contains(b.Analysis.StateSources, step.Authority) {
				return false
			}
		}
		for _, id := range b.Analysis.StateSources {
			if !sources[id] {
				return false
			}
		}
	}
	return true
}

// AcceptsDefinition checks the identity and relationship root pinned by the analysis.
func (d BoundDraft) AcceptsDefinition(def semantic.Definition) bool {
	for _, b := range d.HTTP {
		if b.Analysis == nil {
			continue
		}
		if !b.Analysis.AcceptsRoot(def) || def.Namespace != d.Scope {
			return false
		}
	}
	return true
}

// BindingNull allows the unbounded maximum of a relation in a published plan.
// Omission of optional settings may select defaults, explicit null must not.
func BindingNull(path []string) bool {
	n := len(path)
	return n >= 3 && path[n-3] == "RELATION" && (path[n-2] == "FORWARD" || path[n-2] == "INVERSE") && path[n-1] == "MAX"
}

// ValidRegistration limits deployed PG and ES resource keys to references a binding can select.
func ValidRegistration(scope, source, resource, version string) bool {
	return reference(scope) && reference(source) && reference(resource) && reference(version)
}
