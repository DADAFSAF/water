package acceptance

import (
	"encoding/json"
	"errors"
	"strings"
)

type evidencePage struct {
	SnapshotAsOf *int64 `json:"snapshot_as_of_us"`
	ObservedMax  *int64 `json:"observed_max_available_us"`
	Snapshot     string `json:"snapshot_ref"`
	Object       string `json:"object_id"`
	Existence    string `json:"existence"`
	Next         string `json:"next_cursor"`
	Coverage     struct {
		WatermarkUS       *int64   `json:"watermark_us"`
		MissingPartitions []string `json:"missing_partitions"`
		Complete          *bool    `json:"complete"`
		Reason            string   `json:"reason"`
	} `json:"coverage"`
	Items []evidenceRow `json:"items"`
}

// These failures cannot be established from the returned rows alone.
func readFailure(reason string) bool {
	switch reason {
	case "mcp_contract_mismatch", "mcp_invalid_arguments", "mcp_access_denied", "mcp_result_unknown", "mcp_disconnected", "mcp_tool_failed", "mcp_invalid_result", "mcp_protocol_error", "mcp_discovery_incomplete", "mcp_self_reference",
		"mcp_category_changed", "project_identity_mismatch", "project_unavailable", "project_lookup_timeout", "project_not_found",
		"project_category_unknown", "mcp_tool_unavailable", "field_drift", "source_timeout", "binding_unavailable", "binding_integrity_failed", "source_unconfigured", "page_snapshot_changed", "source_failed":
		return true
	}
	return false
}

func knownSideFailure(reason string) bool {
	switch reason {
	case "object_absent", "object_unknown", "incomplete_coverage", "additional_pages",
		"retraction_unknown", "missing_observation", "ambiguous_observation", "conflicting_revision":
		return true
	}
	return readFailure(reason)
}

func compareSide(got elapsedSide, want ExpectedSide, q ElapsedQuery) error {
	if err := want.checkReferences(got); err != nil {
		return err
	}
	if got.Page == nil && readFailure(want.Reason) {
		return got.checkFailedRead(0)
	}
	pages, err := got.validateEvidence(q, want.Record)
	if err != nil {
		return err
	}
	if readFailure(want.Reason) {
		return got.checkFailedRead(pages)
	}
	return got.Page.checkResult(want, *q.AsOf)
}

func (got elapsedSide) validateEvidence(q ElapsedQuery, expected *ExpectedRecord) (int, error) {
	if got.Binding == "" || got.Digest == "" || got.Page == nil {
		return 0, errors.New("missing provenance or observation page")
	}
	if err := got.Page.validate(q, expected); err != nil {
		return 0, err
	}
	return got.acceptedPages()
}

func (p evidencePage) validate(q ElapsedQuery, expected *ExpectedRecord) error {
	if err := p.validateEnvelope(q.Object); err != nil {
		return err
	}
	if err := p.checkSnapshot(*q.AsOf); err != nil {
		return err
	}
	for _, r := range p.Items {
		if r.Object != q.Object || strings.TrimSpace(r.ID) == "" || r.Revision < 1 || r.Occurred == nil || r.Available == nil ||
			*r.Occurred < *q.Start || *r.Occurred >= *q.End || *r.Available > *q.AsOf {
			return errors.New("observation outside expected scope")
		}
		if p.ObservedMax != nil && *r.Available > *p.ObservedMax {
			return errors.New("record exceeds snapshot progress")
		}
		if err := expected.checkDirectory(r.ExpectedRecord); err != nil {
			return err
		}
	}
	return nil
}

func (p evidencePage) checkResult(want ExpectedSide, cutoff int64) error {
	var reason string
	var selected *ExpectedRecord
	switch {
	case p.Existence == "absent":
		reason = "object_absent"
	case p.Next != "":
		reason = "additional_pages"
	case !*p.Coverage.Complete:
		reason = "incomplete_coverage"
	case p.Existence == "unknown" && len(p.Items) == 0:
		reason = "object_unknown"
	default:
		selected, reason = auditMembers(p.Items, cutoff)
	}
	if reason != want.Reason {
		return errors.New("observation evidence does not support the reported reason")
	}
	if want.Record == nil {
		return nil
	}
	r := want.Record
	if selected == nil || selected.ID != r.ID || selected.Revision != r.Revision || !equalInt(selected.Occurred, r.Occurred) || !equalInt(selected.Available, r.Available) {
		return errors.New("expected observation revision not found")
	}
	return nil
}

// Reject inconsistent history before selecting winners. Count physical repeats
// once for selection, without discarding them from the source evidence.
func auditMembers(rows []evidenceRow, cutoff int64) (*ExpectedRecord, string) {
	latest := make(map[string]int)
	for _, r := range rows {
		if r.RetractionUnknown {
			return nil, "retraction_unknown"
		}
		latest[r.ID] = max(latest[r.ID], r.Revision)
	}
	type version struct {
		id     string
		number int
	}
	seen := make(map[version]evidenceRow)
	var active *ExpectedRecord
	count := 0
	for _, r := range rows {
		key := version{r.ID, r.Revision}
		if prior, ok := seen[key]; ok {
			if prior.Retracted != r.Retracted || *prior.Occurred != *r.Occurred || *prior.Available != *r.Available {
				return nil, "conflicting_revision"
			}
			continue
		}
		seen[key] = r
		if r.Revision == latest[r.ID] && !r.Retracted && *r.Occurred <= cutoff {
			count++
			active = &r.ExpectedRecord
		}
	}
	switch count {
	case 0:
		return nil, "missing_observation"
	case 1:
		return active, ""
	default:
		return nil, "ambiguous_observation"
	}
}

// Older single-page evidence may omit pages_read. Follow-up reads must
// identify the snapshot and cannot start from incomplete coverage.
func (got elapsedSide) acceptedPages() (int, error) {
	n := 1
	if got.Pages != nil {
		n = 0
		if json.Unmarshal(got.Pages, &n) != nil || n < 1 || n > 3 {
			return 0, errors.New("invalid accepted page count")
		}
	}
	p := got.Page
	if len(p.Items) > 200*n || len(p.Snapshot) > 512 || strings.TrimSpace(p.Snapshot) != p.Snapshot || len(p.Next) > 4096 {
		return 0, errors.New("observation page exceeds limits or has an invalid snapshot")
	}
	if n > 1 && (p.Snapshot == "" || !*p.Coverage.Complete || p.Existence == "absent") {
		return 0, errors.New("invalid multi-page evidence")
	}
	if got.Reason == "additional_pages" && p.Snapshot != "" && *p.Coverage.Complete && n < 3 {
		return 0, errors.New("elapsed read stopped before the page limit")
	}
	return n, nil
}

func (got elapsedSide) checkFailedRead(pages int) error {
	if got.Page == nil {
		if got.Pages != nil || got.Reason == "page_snapshot_changed" {
			return errors.New("missing accepted observation page")
		}
		return nil
	}
	switch got.Reason {
	case "mcp_category_changed", "project_identity_mismatch", "project_unavailable", "project_lookup_timeout", "project_not_found", "mcp_self_reference",
		"project_category_unknown", "field_drift", "binding_unavailable", "binding_integrity_failed", "source_unconfigured":
		return errors.New("unresolved source cannot provide an observation page")
	default:
		if got.Pages == nil || pages > 2 || strings.TrimSpace(got.Page.Snapshot) == "" ||
			strings.TrimSpace(got.Page.Next) == "" || !*got.Page.Coverage.Complete || got.Page.Existence == "absent" {
			return errors.New("invalid accepted evidence before follow-up page failure")
		}
	}
	return nil
}

func (p evidencePage) validateEnvelope(object string) error {
	if p.Object != object || p.Items == nil || p.Coverage.Complete == nil ||
		(!*p.Coverage.Complete && strings.TrimSpace(p.Coverage.Reason) == "") {
		return errors.New("missing observation scope or coverage")
	}
	if *p.Coverage.Complete && len(p.Coverage.MissingPartitions) > 0 {
		return errors.New("inconsistent observation partition coverage")
	}
	switch p.Existence {
	case "present", "unknown":
	case "absent":
		if len(p.Items) != 0 || p.Next != "" || !*p.Coverage.Complete {
			return errors.New("contradictory absence claim")
		}
	default:
		return errors.New("missing or invalid existence declaration")
	}
	return nil
}

// Recompute evidence bounds without calling the production page validator.
// Legacy pages can carry a reference alone, but never progress without a cutoff.
func (p evidencePage) checkSnapshot(cutoff int64) error {
	if p.SnapshotAsOf == nil {
		if p.ObservedMax != nil {
			return errors.New("snapshot progress without cutoff")
		}
		return nil
	}
	if p.Snapshot == "" || *p.SnapshotAsOf != cutoff {
		return errors.New("snapshot reference or cutoff mismatch")
	}
	if p.ObservedMax == nil && len(p.Items) > 0 {
		return errors.New("missing snapshot progress")
	}
	if p.ObservedMax != nil && *p.ObservedMax > cutoff {
		return errors.New("snapshot progress beyond cutoff")
	}
	return nil
}
