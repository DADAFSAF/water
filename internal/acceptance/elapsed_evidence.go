package acceptance

import (
	"errors"
	"strings"
)

type evidencePage struct {
	Snapshot  string `json:"snapshot_ref"`
	Object    string `json:"object_id"`
	Existence string `json:"existence"`
	Next      string `json:"next_cursor"`
	Coverage  struct {
		Complete *bool  `json:"complete"`
		Reason   string `json:"reason"`
	} `json:"coverage"`
	Items []evidenceRow `json:"items"`
}

// These failures cannot be established from the returned rows alone.
func readFailure(reason string) bool {
	switch reason {
	case "source_timeout", "binding_unavailable", "source_unconfigured", "page_snapshot_changed", "source_failed":
		return true
	}
	return false
}

func knownSideFailure(reason string) bool {
	switch reason {
	case "object_absent", "object_unknown", "incomplete_coverage", "additional_pages",
		"missing_observation", "ambiguous_observation", "conflicting_revision":
		return true
	}
	return readFailure(reason)
}

func compareSide(got elapsedSide, want ExpectedSide, q ElapsedQuery) error {
	if err := want.checkReferences(got); err != nil {
		return err
	}
	if got.Page == nil && readFailure(want.Reason) {
		return got.checkFailedRead()
	}
	if got.Binding == "" || got.Digest == "" || got.Page == nil {
		return errors.New("missing provenance or observation page")
	}
	if err := got.Page.validate(q, want.Record); err != nil {
		return err
	}
	if readFailure(want.Reason) {
		return got.checkFailedRead()
	}
	return got.Page.checkResult(want, *q.AsOf)
}

func (p evidencePage) validate(q ElapsedQuery, expected *ExpectedRecord) error {
	if p.Object != q.Object || p.Items == nil || p.Coverage.Complete == nil ||
		(!*p.Coverage.Complete && strings.TrimSpace(p.Coverage.Reason) == "") {
		return errors.New("missing observation scope or coverage")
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
	for _, r := range p.Items {
		if r.Object != q.Object || strings.TrimSpace(r.ID) == "" || r.Revision < 1 || r.Occurred == nil || r.Available == nil ||
			*r.Occurred < *q.Start || *r.Occurred >= *q.End || *r.Available > *q.AsOf {
			return errors.New("observation outside expected scope")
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

// Audit the highest visible revisions in two passes. Count physical repeats
// once for selection, without discarding them from the source evidence.
func auditMembers(rows []evidenceRow, cutoff int64) (*ExpectedRecord, string) {
	latest := make(map[string]int)
	for _, r := range rows {
		latest[r.ID] = max(latest[r.ID], r.Revision)
	}
	seen := make(map[string]evidenceRow)
	var active *ExpectedRecord
	count := 0
	for _, r := range rows {
		if r.Revision != latest[r.ID] {
			continue
		}
		if prior, ok := seen[r.ID]; ok {
			if prior.Retracted != r.Retracted || *prior.Occurred != *r.Occurred || *prior.Available != *r.Available {
				return nil, "conflicting_revision"
			}
			continue
		}
		seen[r.ID] = r
		if !r.Retracted && *r.Occurred <= cutoff {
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

func (got elapsedSide) checkFailedRead() error {
	if got.Page == nil {
		if got.Pages != 0 || got.Reason == "page_snapshot_changed" {
			return errors.New("missing accepted observation page")
		}
		return nil
	}
	if got.Reason == "source_failed" || got.Reason == "page_snapshot_changed" {
		if got.Pages < 1 || got.Pages > 2 || strings.TrimSpace(got.Page.Snapshot) == "" ||
			strings.TrimSpace(got.Page.Next) == "" || !*got.Page.Coverage.Complete || got.Page.Existence == "absent" {
			return errors.New("invalid accepted evidence before follow-up page failure")
		}
	}
	return nil
}
