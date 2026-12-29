package transport

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/registry"
)

// ConfigureSources freezes the deployment's readers before wiring routes and publication checks.
func (d *Directory) ConfigureSources() error {
	readers, err := registry.New(registry.HTTP(d.ObservationSources), registry.Postgres(d.CountSources), registry.Elasticsearch(d.SearchSources))
	if err != nil {
		return err
	}
	d.Sources = readers
	return nil
}

// ValidateSources checks only local metadata, never the availability of business records.
func (d Directory) ValidateSources(b catalog.BoundDraft) error {
	_, err := d.validateSources(b, (*registry.Registry).Validate)
	return err
}

// ValidateRegistrations pairs with the store's mandatory template validator at publication.
func (d Directory) ValidateRegistrations(b catalog.BoundDraft) error {
	_, err := d.validateSources(b, (*registry.Registry).ValidateRegistration)
	return err
}

type sourceCheck func(*registry.Registry, string, catalog.SourceBinding) error

func (d Directory) validateSources(b catalog.BoundDraft, check sourceCheck) (string, error) {
	if err := b.Validate(); err != nil {
		return "", err
	}
	if d.Sources == nil {
		if err := d.ConfigureSources(); err != nil {
			return "", err
		}
	}
	for _, h := range b.HTTP {
		if err := d.validateHTTPSource(b.Scope, h, check); err != nil {
			return h.Dataset, err
		}
	}
	for _, item := range b.Datasets {
		if err := d.validateSource(b.Scope, item, check); err != nil {
			return item.Dataset, err
		}
	}
	issues := d.stateRestrictions(b)
	for _, h := range b.HTTP {
		if issue, found := issues[h.Dataset]; found {
			return h.Dataset, &stateSourceIssue{issue, h.Dataset}
		}
	}
	return d.elapsedRoleIssue(b)
}

type bindingDeclaration interface {
	SourceBinding() (catalog.SourceBinding, error)
}

func (d Directory) validateHTTPSource(scope string, h catalog.HTTPBinding, check sourceCheck) error {
	if _, err := d.toolRegistration(scope, h); err != nil {
		return err
	}
	return d.validateSource(scope, h, check)
}

func (d Directory) validateSource(scope string, declaration bindingDeclaration, check sourceCheck) error {
	b, err := declaration.SourceBinding()
	if err != nil {
		return err
	}
	err = check(d.Sources, scope, b)
	var drift *source.FieldDrift
	if errors.As(err, &drift) {
		return err
	}
	if err == nil || errors.Is(err, catalog.ErrProjectMapping) || errors.Is(err, catalog.ErrInvalidBinding) {
		return err
	}
	return errSourceRegistration
}

func historyFilter(raw string) (catalog.ReleaseFilter, bool) {
	values, err := url.ParseQuery(raw)
	id := values.Get("request_id")
	if err != nil || values.Has("request_id") && (len(values["request_id"]) != 1 || strings.TrimSpace(id) == "" || len(id) > 128 || strings.ContainsRune(id, 0)) {
		return catalog.ReleaseFilter{}, false
	}
	values.Del("request_id")
	before, limit, ok := publicationPagination(values.Encode())
	return catalog.ReleaseFilter{RequestID: id, Before: before, Limit: limit + 1}, ok
}

func (d Directory) history(w http.ResponseWriter, r *http.Request) {
	definition := r.PathValue("definition")
	filter, ok := historyFilter(r.URL.RawQuery)
	if !ok || !publicationID.MatchString(definition) {
		fail(w, r, "invalid history request", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := d.Bindings.ListReleases(ctx, r.PathValue("project"), definition, filter)
	if bindingFailure(w, r, err) {
		return
	}
	next := ""
	limit := filter.Limit - 1
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[limit-1].Publication
	}
	writeRun(w, 200, struct {
		Items []catalog.Release `json:"items"`
		Next  string            `json:"next_before,omitempty"`
	}{rows, next})
}

// Metadata checks and the transaction share the caller's deadline. Do not let
// gateway discovery consume the five seconds reserved for the database.
const releaseWrite = 5 * time.Second
const releaseChecks = budget.Query - releaseWrite

func (d Directory) switchChecked(ctx, checks context.Context, change catalog.Change) (string, error) {
	if err := checks.Err(); err != nil {
		return "", err
	}
	write, cancel := context.WithTimeout(ctx, releaseWrite)
	defer cancel()
	return d.Bindings.SwitchProjectDraft(write, change)
}

func (d Directory) inspectRelease(w http.ResponseWriter, r *http.Request) {
	def, pub := r.PathValue("definition"), r.PathValue("publication")
	if !publicationID.MatchString(def) || !publicationID.MatchString(pub) {
		fail(w, r, "invalid release", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), releaseChecks)
	defer cancel()
	snapshot, err := d.Bindings.ReadRelease(ctx, r.PathValue("project"), def, pub)
	if bindingFailure(w, r, err) {
		return
	}
	issue := d.releaseCompatibility(ctx, snapshot.BoundDraft)
	writeRun(w, 200, struct {
		catalog.ReleaseSnapshot
		Compatible bool          `json:"compatible"`
		Issue      *releaseIssue `json:"compatibility_issue,omitempty"`
	}{snapshot, issue == nil, issue})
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

func (d Directory) canRestore(w http.ResponseWriter, r *http.Request, b catalog.BoundDraft, gate error) bool {
	if len(b.HTTP) > 0 && interfaceFailure(w, r, gate) {
		return false
	}
	err := d.ValidateSources(b)
	if err == nil {
		return true
	}
	if fieldFailure(w, r, err) {
		return false
	}
	if errors.Is(err, catalog.ErrProjectMapping) || errors.Is(err, errSourceRegistration) || errors.Is(err, catalog.ErrAdapterConfig) {
		bindingFailure(w, r, err)
	} else {
		fail(w, r, "incompatible published sources", 422)
	}
	return false
}

func (d Directory) rollback(w http.ResponseWriter, r *http.Request) {
	var input rollbackInput
	scope, def := r.PathValue("project"), r.PathValue("definition")
	if !publicationID.MatchString(def) || !decodeNonNull(w, r, &input) || !input.valid() {
		fail(w, r, "invalid rollback request", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), releaseChecks)
	defer cancel()
	if !d.requireProject(ctx, w, r, scope) {
		return
	}
	target, err := d.Bindings.ReadRelease(ctx, scope, def, input.Target)
	if bindingFailure(w, r, err) {
		return
	}
	if target.Active {
		codedFailure(w, r, 409, "publication_already_active", "target already active")
		return
	}
	gate := d.releaseGate(ctx, target.BoundDraft)
	if !d.canRestore(w, r, target.BoundDraft, gate) {
		return
	}
	id, err := d.switchChecked(r.Context(), ctx, catalog.Change{InterfaceError: gate, Definition: def, Scope: scope, Actor: r.PathValue("client"), RequestID: input.RequestID,
		Revision: input.Revision, ExpectedPublication: input.Expected, RollbackTo: target.Version})
	if !bindingFailure(w, r, err) {
		writeRun(w, 201, map[string]any{"publication_id": id, "version_id": target.Version, "active_revision": target.Revision})
	}
}

// State sources are required at publication. Already published queries may
// still return independent metrics when an auxiliary source later disappears.
func (d Directory) stateRestrictions(b catalog.BoundDraft) map[string]registry.Decision {
	byName := make(map[string]catalog.HTTPBinding, len(b.HTTP))
	for _, h := range b.HTTP {
		byName[h.Dataset] = h
	}
	var issues map[string]registry.Decision
	for _, h := range b.HTTP {
		if h.Analysis == nil {
			continue
		}
		for _, id := range h.Analysis.StateSources {
			ref, ok := byName[id]
			if ok && d.ObservationSources != nil && d.ObservationSources.SupportsAnalysis(b.Scope, ref) {
				continue
			}
			if issues == nil {
				issues = make(map[string]registry.Decision)
			}
			if ref.Projection != nil {
				issues[h.Dataset] = registry.Decision{Code: "analysis_unsupported", Field: "analysis.state_sources", Message: "辅助状态来源 " + id + " 仅映射了 " + ref.Projection.Operation + "，请改用分析契约"}
			} else {
				issues[h.Dataset] = registry.Decision{Code: "source_unconfigured", Field: "analysis.state_sources", Message: "请检查辅助状态来源 " + id + " 的分析能力登记"}
			}
			break
		}
	}
	return issues
}
