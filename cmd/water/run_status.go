package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/DADAFSAF/water/internal/task"
)

// runFields preserves the raw payload and rejects ambiguous top-level keys.
func runFields(data []byte) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(data))
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, 3)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] != nil || len(fields) == 3 {
			return nil
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return nil
		}
		fields[name] = raw
	}
	if last, err := dec.Token(); err != nil || last != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return nil
	}
	return fields
}

// Buffer a single bounded task response before emitting anything to a pipeline.
func writeRunStatus(out io.Writer, res *http.Response, id string) error {
	const limit = (2 << 20) + 4096 // waterd payload budget plus the response envelope
	if res.StatusCode != http.StatusOK {
		return errors.New("expected HTTP 200 for a Water run status")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit || !validRunStatus(runFields(data), id) {
		return errors.New("invalid Water run status")
	}
	_, err = out.Write(data)
	return err
}

func validRunStatus(fields map[string]json.RawMessage, id string) bool {
	var actual, state string
	if json.Unmarshal(fields["run_id"], &actual) != nil || actual != id || json.Unmarshal(fields["state"], &state) != nil {
		return false
	}
	switch state {
	case "queued", "running", "cancelled", "timed_out":
		return len(fields) == 2
	case "failed":
		var problem task.Problem
		return len(fields) == 3 && decodeRunPart(fields["problem"], &problem) &&
			strings.TrimSpace(problem.Code) != "" && !slices.Contains(problem.IDs, "")
	case "succeeded":
		return len(fields) == 3 && hasEvolutionResult(fields["result"])
	default:
		return false
	}
}

func decodeRunPart(raw json.RawMessage, dst any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil
}

var runDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Check the declared provenance format. Only the original input permits a replay.
func validProvenance(p *task.Provenance) bool {
	return p != nil && strings.TrimSpace(p.AlgorithmVersion) != "" &&
		runDigest.MatchString(p.DataVersion) && runDigest.MatchString(p.RuleVersion) &&
		runDigest.MatchString(p.InputDigest) && runDigest.MatchString(p.ResultDigest)
}

// Required zero-valued clocks and coverage flags must be present on the wire.
type runResult struct {
	Object     string           `json:"object_id"`
	Axis       string           `json:"axis"`
	Initial    string           `json:"initial_state"`
	Final      string           `json:"final_state"`
	Start      *int64           `json:"window_start_us"`
	End        *int64           `json:"window_end_us"`
	Cutoff     *int64           `json:"as_of_us"`
	Applied    []task.Change    `json:"applied"`
	Excluded   []task.Exclusion `json:"excluded"`
	Provenance *task.Provenance `json:"provenance"`
	Coverage   *struct {
		Initial  string `json:"initial_state"`
		Complete *bool  `json:"complete"`
		Evidence string `json:"evidence_ref"`
	} `json:"coverage"`
	Intervals []struct {
		Start    *int64 `json:"start_us"`
		End      *int64 `json:"end_us"`
		Duration *int64 `json:"duration_us"`
	} `json:"closed_intervals"`
}

func hasEvolutionResult(raw json.RawMessage) bool {
	var r runResult
	return decodeRunPart(raw, &r) && r.Object != "" && r.Axis != "" && r.Initial != "" && r.Final != "" &&
		r.Start != nil && r.End != nil && *r.Start < *r.End && r.Cutoff != nil &&
		validProvenance(r.Provenance) && r.validSteps() && r.validCoverage()
}

func (r *runResult) validSteps() bool {
	for _, c := range r.Applied {
		if c.ID == "" || c.Revision < 1 || c.Available == nil || c.Occurred == nil || c.Retracted ||
			*c.Available > *r.Cutoff || *c.Occurred < *r.Start || *c.Occurred >= *r.End ||
			c.From == "" || c.To == "" || (c.Scope == "") != (c.Position == nil) {
			return false
		}
	}
	for _, x := range r.Excluded {
		if x.ID == "" || x.Revision < 1 || (x.Reason != "retracted" && x.Reason != "outside_window") {
			return false
		}
	}
	return r.Applied != nil && r.Excluded != nil
}

func (r *runResult) validCoverage() bool {
	c := r.Coverage
	if c == nil {
		return len(r.Intervals) == 0
	}
	if c.Initial != r.Initial || c.Complete == nil || c.Evidence == "" {
		return false
	}
	for _, span := range r.Intervals {
		if !*c.Complete || span.Start == nil || span.End == nil || span.Duration == nil ||
			*span.Start < *r.Start || *span.End >= *r.End || *span.End < *span.Start ||
			*span.Duration < 0 || *span.End-*span.Start != *span.Duration {
			return false
		}
	}
	return true
}
