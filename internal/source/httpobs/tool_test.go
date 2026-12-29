package httpobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
)

const snapshotConfig = `[{"scope":"P","source_project":"P","service":"audit","tool":"state","snapshots":"current","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"}}]`

func TestToolSnapshotIsolation(t *testing.T) {
	calls := 0
	call := func(ctx context.Context, tool Tool, args json.RawMessage) (json.RawMessage, error) {
		calls++
		if tool.Name != "state" || string(args) != `{"as_of_us":9007199254740993,"object_id":"0007","view":"snapshot"}` {
			t.Fatal(tool.Name, string(args))
		}
		return json.RawMessage(`{"object_id":"0007","observation":{"record_id":"r","revision":1,"state":"open","available_at_us":0}}`), nil
	}
	reg, err := (*Registry)(nil).WithTools(snapshotConfig, call)
	if err != nil {
		t.Fatal(err)
	}
	b := catalog.HTTPBinding{Service: "audit", Dataset: "state", Path: ToolPath + "P/state", Contract: "v1"}
	if _, err = reg.Resolve("Q", b); !errors.Is(err, ErrUnconfigured) {
		t.Fatal(err)
	}
	raw, err := reg.Resolve("P", b)
	if err != nil {
		t.Fatal(err)
	}
	reader := raw.(*Reader)
	q := source.SnapshotQuery{ObjectID: "0007", AsOfUS: 9007199254740993}
	got, err := reader.ReadSnapshot(t.Context(), q)
	if err != nil || got.Observation == nil || got.Observation.State != "open" {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = reader.ReadSnapshot(ctx, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	q.AtUS = &q.AsOfUS
	if _, err = reader.ReadSnapshot(t.Context(), q); !errors.Is(err, source.ErrSnapshotHistoryUnsupported) {
		t.Fatal(err)
	}
	if _, err = reader.Read(t.Context(), source.Query{}); !errors.Is(err, source.ErrObservationUnsupported) || calls != 1 {
		t.Fatal(err, calls)
	}
	b.Projection = &catalog.Projection{Operation: "observations"}
	if _, err = reg.Resolve("P", b); !errors.Is(err, source.ErrObservationUnsupported) {
		t.Fatal(err)
	}
}

func TestToolRegistrationIsolation(t *testing.T) {
	if _, err := NewRegistry(`[{"scope":"P","service":"audit","url":"http://localhost/mcp-tools/P/state","contract":"v1"}]`); err == nil {
		t.Fatal("tool path reused by direct HTTP")
	}
	call := func(context.Context, Tool, json.RawMessage) (json.RawMessage, error) {
		t.Fatal("called during configuration")
		return nil, nil
	}
	for _, invalid := range []string{"water", "mcp_code", "../other", "https://other", "admin/api"} {
		if _, err := (*Registry)(nil).WithTools(strings.Replace(snapshotConfig, "audit", invalid, 1), call); err == nil {
			t.Fatal(invalid)
		}
	}
	raw := json.RawMessage(`{"type":"object"}`)
	tool := Tool{Input: raw, Output: raw}
	for _, hints := range []string{`{}`, `null`, `{"readOnlyHint":true,"readOnlyHint":false}`, `{"readOnlyHint":true,"destructiveHint":true}`} {
		if tool.Matches(raw, raw, json.RawMessage(hints)) {
			t.Fatal(hints)
		}
	}
}

func TestToolSnapshotMappedScope(t *testing.T) {
	const config = `[{"scope":"P","source_project":"Q","service":"audit","tool":"state","snapshots":"history","contract":"v1","input_schema":{"type":"object"},"output_schema":{"type":"object"},"field_roles":{"key":"object_id","sample":"snapshot","sample.id":"record_id","sample.rev":"revision","sample.value":"state","sample.when":"observed_at_us","sample.visible":"available_at_us"}}]`
	const fact = `{"key":"0007","sample":{"id":"r","rev":2,"value":"ready","when":10,"visible":12}}`
	var data string
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	reg, err := (*Registry)(nil).WithTools(config, func(_ context.Context, _ Tool, args json.RawMessage) (json.RawMessage, error) {
		calls++
		if string(args) != `{"as_of_us":12,"at_us":10,"object_id":"0007","view":"snapshot"}` {
			t.Fatal(string(args))
		}
		if calls == 1 {
			cancel()
		}
		return json.RawMessage(data), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b := catalog.HTTPBinding{Dataset: "checks", Service: "audit", Path: ToolPath + "Q/state", Contract: "v1", Projection: &catalog.Projection{
		Operation: "snapshot", Records: catalog.KeyPath{"sample"},
		Envelope: map[string]catalog.KeyPath{"object_id": {"key"}},
		Fields:   map[string]catalog.KeyPath{"record_id": {"id"}, "revision": {"rev"}, "state": {"value"}, "observed_at_us": {"when"}, "available_at_us": {"visible"}},
	}}
	reader, err := reg.Resolve("P", b)
	if err != nil {
		t.Fatal(err)
	}
	snapshots := reader.(source.SnapshotReader)
	at := int64(10)
	q := source.SnapshotQuery{ObjectID: "0007", AtUS: &at, AsOfUS: 12}
	data = fact
	if got, err := snapshots.ReadSnapshot(ctx, q); !errors.Is(err, context.Canceled) || got.Observation != nil || calls != 1 {
		t.Fatal(got, err, calls)
	}
	for _, tc := range []struct{ from, to, column, actual string }{
		{"0007", "0008", "key", "different_object"},
		{"10", "11", "sample.when", "after_snapshot_time"},
		{"12", "13", "sample.visible", "after_as_of_us"},
	} {
		data = strings.Replace(fact, tc.from, tc.to, 1)
		got, err := snapshots.ReadSnapshot(t.Context(), q)
		var drift *source.FieldDrift
		if got.Observation != nil || !errors.Is(err, ToolError("mcp_invalid_result")) || !errors.As(err, &drift) || drift.Column != tc.column || drift.Actual != tc.actual {
			t.Fatal(got, err, drift)
		}
	}
	data = fact
	got, err := snapshots.ReadSnapshot(t.Context(), q)
	if err != nil || got.Observation == nil || got.Observation.Revision != 2 || got.Observation.State != "ready" || calls != 5 {
		t.Fatal(got, err, calls)
	}
}
