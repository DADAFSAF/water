package catalog

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/DADAFSAF/water/internal/core/model"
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
	Dataset   string         `json:"dataset"`
	Service   string         `json:"service"`
	Path      string         `json:"path"`
	Contract  string         `json:"contract"`
	MemberSum *MemberSumSpec `json:"member_sum,omitempty"`
}

// MemberSumSpec declares the one additive quantity provided by this HTTP dataset.
type MemberSumSpec struct {
	Routing *MemberRouting `json:"routing,omitempty"`
	Measure string         `json:"measure"`
	Unit    string         `json:"unit"`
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
	_, err := model.ElapsedUS(0, 0, e.OutputUnit())
	return err == nil && e.Start != e.End && seen[e.Start] && seen[e.End]
}

// ErrElapsedNotFound indicates that the scoped publication has no elapsed-time declaration.
var ErrElapsedNotFound = errors.New("published elapsed declaration not found")

// Validate checks the shape of the binding and that each dataset selects one source.
func (d BoundDraft) Validate() error {
	total := len(d.HTTP) + len(d.Datasets)
	if !reference(d.Scope) || total == 0 || total > 64 {
		return ErrInvalidBinding
	}
	seen := make(map[string]bool, total)
	for _, b := range d.HTTP {
		if !b.valid() || seen[b.Dataset] {
			return ErrInvalidBinding
		}
		seen[b.Dataset] = true
	}
	for _, b := range d.Datasets {
		if e := d.Elapsed; e != nil && (b.Dataset == e.Start || b.Dataset == e.End) && !b.SupportsElapsed() {
			return ErrInvalidBinding
		}
		if seen[b.Dataset] || b.Validate() != nil {
			return ErrInvalidBinding
		}
		seen[b.Dataset] = true
	}
	if e := d.Elapsed; e != nil && !e.valid(seen) {
		return ErrInvalidBinding
	}
	return nil
}

func (b HTTPBinding) valid() bool {
	u, err := url.ParseRequestURI(b.Path)
	return b.MemberSum.valid() && reference(b.Service) && reference(b.Dataset) && reference(b.Contract) &&
		len(b.Path) <= 512 && err == nil && strings.HasPrefix(b.Path, "/") && !u.IsAbs() && u.Host == "" &&
		u.RawQuery == "" && !u.ForceQuery && u.Path == b.Path && path.Clean(b.Path) == b.Path &&
		!strings.ContainsAny(b.Path, "\\#%")
}

var bindingReference = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func reference(value string) bool {
	return value != "." && value != ".." && bindingReference.MatchString(value)
}

// PublishedHTTPBinding includes the immutable identity and digest used for replay.
type PublishedHTTPBinding struct {
	ID     string
	Digest string
	HTTPBinding
}
