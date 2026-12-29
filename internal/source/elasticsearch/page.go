package elasticsearch

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/DADAFSAF/water/internal/jsoncheck"
	"github.com/DADAFSAF/water/internal/source"
)

type searchResponse struct {
	PITID string `json:"pit_id"`
	Aggs  struct {
		Progress struct {
			Value *float64 `json:"value"`
		} `json:"progress"`
	} `json:"aggregations"`
	TerminatedEarly bool  `json:"terminated_early"`
	TimedOut        *bool `json:"timed_out"`
	Shards          struct {
		Failed *int `json:"failed"`
	} `json:"_shards"`
	Hits struct {
		Rows []hit `json:"hits"`
	} `json:"hits"`
}

type hit struct {
	Fields map[string][]json.RawMessage `json:"fields"`
	Sort   []json.RawMessage            `json:"sort"`
}

type sortKey struct {
	Tie  int64 `json:",omitempty"`
	Time int64
	ID   string
}

type cursor struct {
	Scope string
	Key   sortKey
}

func (r Reader) scope(q source.Query) string {
	q.Cursor = ""
	// Each public page refreshes visibility while retaining its event/sort position.
	if q.RefreshVisibility {
		q.AsOfUS = 0
	}
	// An implicit project value and an explicit default select the same rows.
	value := r.projectValue
	if value == r.project {
		value = ""
	}
	data, _ := json.Marshal(struct {
		Endpoint, Project string
		Registration      registeredResource
		Value             string `json:",omitempty"`
		Fields            fields
		Query             source.Query
	}{r.endpoint, r.project, r.registration, value, r.fields, q})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (r Reader) cursor(q source.Query) ([]any, error) {
	if q.Cursor == "" {
		return nil, nil
	}
	data, err := base64.RawURLEncoding.DecodeString(q.Cursor)
	var c struct {
		Scope string
		Key   struct {
			Time *int64
			ID   string
		}
	}
	if err != nil || !jsoncheck.Decode(data, &c, jsoncheck.NonNull) || c.Scope != r.scope(q) {
		return nil, source.ErrInvalidCursor
	}
	if strings.TrimSpace(c.Key.ID) == "" || len(c.Key.ID) > 512 ||
		c.Key.Time == nil || *c.Key.Time < q.StartUS || *c.Key.Time >= q.EndUS {
		return nil, source.ErrInvalidCursor
	}
	return []any{*c.Key.Time, c.Key.ID}, nil
}

func (r Reader) page(resp searchResponse, q source.Query, after []any) (source.Page, error) {
	if *resp.TimedOut {
		return source.Page{}, context.DeadlineExceeded
	}
	if resp.TerminatedEarly || *resp.Shards.Failed != 0 || len(resp.Hits.Rows) > q.Limit+1 {
		return source.Page{}, errors.New("incomplete Elasticsearch search")
	}
	partial := false
	page := source.Page{ObjectID: q.ObjectID, Existence: "unknown", Items: []source.Record{}, Coverage: source.Coverage{Complete: &partial, Reason: "index_window_coverage_unverified"}}
	var previous sortKey
	if len(after) != 0 {
		previous = sortKey{Time: after[0].(int64), ID: after[1].(string)}
		if len(after) == 3 {
			previous.Tie = after[2].(int64)
		}
	}
	for i, h := range resp.Hits.Rows {
		record, key, err := r.orderedRecord(h, previous)
		if err != nil {
			return source.Page{}, err
		}
		if i == q.Limit {
			// The extra hit is not included in Page.Validate, but it authorizes a next cursor.
			if err := record.Validate(q); err != nil {
				return source.Page{}, err
			}
			data, _ := json.Marshal(cursor{Scope: r.scope(q), Key: previous})
			page.Next = base64.RawURLEncoding.EncodeToString(data)
			break
		}
		page.Items = append(page.Items, record)
		previous = key
	}
	if len(page.Items) > 0 {
		page.Existence = "present"
	}
	if err := page.Validate(q, false); err != nil {
		return source.Page{}, err
	}
	return page, nil
}

func (r Reader) record(h hit) (source.Record, sortKey, error) {
	f := r.fields
	row := source.Record{RetractionUnknown: true}
	var key sortKey
	if err := r.checkProject(h); err != nil {
		return row, key, err
	}
	var occurred, available int64

	for _, m := range []struct {
		role, column, kind string
		dst                any
	}{
		{"object_id", f.Object, "string", &row.ObjectID}, {"record_id", f.Record, "string", &row.ID},
		{"revision", f.Revision, "integer", &row.Revision}, {"occurred_at_us", f.Occurred, "integer", &occurred},
		{"available_at_us", f.Available, "integer", &available},
	} {
		if !field(h, m.column, m.dst) {
			return row, key, fieldError(h, m.role, m.column, m.kind)
		}
	}
	if !r.validTie(h.Sort, &key) || string(h.Sort[0]) == "null" || json.Unmarshal(h.Sort[0], &key.Time) != nil || json.Unmarshal(h.Sort[1], &key.ID) != nil ||
		key.Time != occurred || key.ID != row.ID || len(key.ID) > 512 {
		return row, key, errors.New("invalid Elasticsearch sort key")
	}
	if h.hasField(f.Message) && !field(h, f.Message, &row.Message) {
		return row, key, fieldError(h, "message", f.Message, "string")
	}
	if err := r.directoryFields(h, &row); err != nil {
		return row, key, err
	}
	row.Occurred, row.Available = &occurred, &available
	return row, key, nil
}

func (r Reader) checkProject(h hit) error {
	if r.dedicated {
		return nil
	}
	var project string
	if !field(h, r.fields.Project, &project) {
		return fieldError(h, "project_id", r.fields.Project, "string")
	}
	if project != r.projectValue {
		return errors.New("invalid Elasticsearch project")
	}
	return nil
}

func fieldError(h hit, role, column, kind string) error {
	values := h.Fields[column]
	actual := "incompatible"
	switch {
	case len(values) == 0:
		actual = "missing"
	case len(values) > 1:
		actual = "multiple"
	case string(values[0]) == "null":
		actual = "null"
	}
	return &source.FieldDrift{Field: role, Column: column, Expected: kind, Actual: actual}
}

// Optional fields may be absent. A present field must carry exactly one value.
func (h hit) hasField(name string) bool {
	_, present := h.Fields[name]
	return name != "" && present
}

func field(h hit, name string, target any) bool {
	values := h.Fields[name]
	return len(values) == 1 && string(values[0]) != "null" && json.Unmarshal(values[0], target) == nil
}

func (r Reader) directoryFields(h hit, row *source.Record) error {
	for _, mapping := range []struct {
		role, name string
		target     *string
	}{{"module_id", r.fields.Module, &row.ModuleID}, {"endpoint_id", r.fields.Endpoint, &row.EndpointID}} {
		if !h.hasField(mapping.name) {
			continue
		}
		if !field(h, mapping.name, mapping.target) {
			var id int64
			if !field(h, mapping.name, &id) || id <= 0 {
				return fieldError(h, mapping.role, mapping.name, "string or positive integer")
			}
			*mapping.target = strconv.FormatInt(id, 10)
		}
		raw := h.Fields[mapping.name][0]
		if mapping.role == "module_id" {
			row.SourceModuleID = &raw
		} else {
			row.SourceEndpointID = &raw
		}
	}
	name := r.fields.EndpointName
	if h.hasField(name) && !field(h, name, &row.EndpointName) {
		return fieldError(h, "endpoint_name", name, "string")
	}
	return nil
}

func (r Reader) orderedRecord(h hit, previous sortKey) (source.Record, sortKey, error) {
	record, key, err := r.record(h)
	if err != nil {
		return source.Record{}, sortKey{}, err
	}
	if previous.ID != "" && (key.Time < previous.Time || (key.Time == previous.Time && (key.ID < previous.ID || key.ID == previous.ID && key.Tie <= previous.Tie))) {
		return source.Record{}, sortKey{}, errors.New("unordered or repeated Elasticsearch sort key")
	}
	return record, key, nil
}
