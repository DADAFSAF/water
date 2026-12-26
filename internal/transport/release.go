package transport

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/catalog"
)

// ValidateSources resolves pinned references against this process's read-only registrations.
// It performs no business reads and makes no claim about current upstream availability.
func (d Directory) ValidateSources(b catalog.BoundDraft) error {
	if b.Validate() != nil || !d.analysisSourcesConfigured(b) {
		return catalog.ErrInvalidBinding
	}
	for _, h := range b.HTTP {
		if d.ObservationSources == nil {
			return catalog.ErrInvalidBinding
		}
		if _, err := d.ObservationSources.Resolve(b.Scope, h); err != nil {
			return catalog.ErrInvalidBinding
		}
	}
	for _, item := range b.Datasets {
		err := d.validateDataset(b.Scope, item)
		if errors.Is(err, catalog.ErrProjectMapping) {
			return catalog.ErrProjectMapping
		}
		if err != nil {
			return catalog.ErrInvalidBinding
		}
	}
	return nil
}

func (d Directory) validateDataset(scope string, b catalog.DatasetBinding) error {
	if b.Adapter == "elasticsearch" && d.SearchSources != nil {
		_, err := d.SearchSources.Resolve(scope, b)
		return err
	}
	if b.Adapter != "postgres" || d.CountSources == nil {
		return catalog.ErrInvalidBinding
	}
	if b.HasTemplates() {
		if err := d.CountSources.ValidateTemplates(catalog.BoundDraft{Scope: scope, Datasets: []catalog.DatasetBinding{b}}); err != nil {
			return err
		}
	}
	_, err := d.CountSources.Resolve(scope, b)
	return err
}

func (d Directory) history(w http.ResponseWriter, r *http.Request) {
	definition := r.PathValue("definition")
	before, limit, ok := publicationPagination(r.URL.RawQuery)
	if !ok || !publicationID.MatchString(definition) {
		fail(w, r, "invalid history request", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := d.Bindings.ReleaseHistory(ctx, r.PathValue("project"), definition, before, limit+1)
	if bindingFailure(w, r, err) {
		return
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[limit-1].Publication
	}
	writeRun(w, 200, struct {
		Items []catalog.Release `json:"items"`
		Next  string            `json:"next_before,omitempty"`
	}{rows, next})
}

func (d Directory) inspectRelease(w http.ResponseWriter, r *http.Request) {
	def, pub := r.PathValue("definition"), r.PathValue("publication")
	if !publicationID.MatchString(def) || !publicationID.MatchString(pub) {
		fail(w, r, "invalid release", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	snapshot, err := d.Bindings.ReadRelease(ctx, r.PathValue("project"), def, pub)
	if bindingFailure(w, r, err) {
		return
	}
	writeRun(w, 200, struct {
		catalog.ReleaseSnapshot
		Compatible bool `json:"compatible"`
	}{snapshot, d.ValidateSources(snapshot.BoundDraft) == nil})
}

type rollbackInput struct {
	Target    string `json:"target_publication"`
	Expected  string `json:"expected_publication"`
	Revision  int64  `json:"revision"`
	RequestID string `json:"request_id"`
}

func (v rollbackInput) valid() bool {
	return publicationID.MatchString(v.Target) && publicationID.MatchString(v.Expected) && v.Target != v.Expected && v.Revision > 0 && strings.TrimSpace(v.RequestID) != "" && len(v.RequestID) <= 128
}

func (d Directory) rollback(w http.ResponseWriter, r *http.Request) {
	var input rollbackInput
	scope, def := r.PathValue("project"), r.PathValue("definition")
	if !publicationID.MatchString(def) || !decodeNonNull(w, r, &input) || !input.valid() {
		fail(w, r, "invalid rollback request", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if !d.requireProject(ctx, w, r, scope) {
		return
	}
	target, err := d.Bindings.ReadRelease(ctx, scope, def, input.Target)
	if bindingFailure(w, r, err) {
		return
	}
	if target.Active {
		fail(w, r, "target already active", 409)
		return
	}
	err = d.ValidateSources(target.BoundDraft)
	if errors.Is(err, catalog.ErrProjectMapping) {
		bindingFailure(w, r, err)
		return
	}
	if err != nil {
		fail(w, r, "incompatible published sources", 422)
		return
	}
	id, err := d.Bindings.SwitchProjectDraft(ctx, catalog.Change{Definition: def, Scope: scope, Actor: r.PathValue("client"), RequestID: input.RequestID,
		Revision: input.Revision, ExpectedPublication: input.Expected, RollbackTo: target.Version})
	if !bindingFailure(w, r, err) {
		writeRun(w, 201, map[string]any{"publication_id": id, "version_id": target.Version, "active_revision": target.Revision})
	}
}

func (d Directory) analysisSourcesConfigured(b catalog.BoundDraft) bool {
	required := map[string]bool{}
	for _, h := range b.HTTP {
		if h.Analysis != nil {
			for _, ref := range h.Analysis.StateSources {
				required[ref] = true
			}
		}
	}
	for _, h := range b.HTTP {
		if required[h.Dataset] && (d.ObservationSources == nil || !d.ObservationSources.SupportsAnalysis(b.Scope, h)) {
			return false
		}
	}
	return true
}
