package transport

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
)

type toolReleaseStore struct {
	BindingStore
	draft    catalog.BoundDraft
	switches int
}

func (s *toolReleaseStore) PublicationBindings(context.Context, string, string, int64) (catalog.BoundDraft, error) {
	return s.draft, nil
}

func (s *toolReleaseStore) ReadRelease(context.Context, string, string, string) (catalog.ReleaseSnapshot, error) {
	return catalog.ReleaseSnapshot{BoundDraft: s.draft}, nil
}

func (s *toolReleaseStore) ReadSourceBinding(context.Context, string, string, string) (catalog.PublishedSourceBinding, error) {
	b, err := s.draft.HTTP[0].SourceBinding()
	return catalog.PublishedSourceBinding{SourceBinding: b, ID: "fixed-id", Digest: "fixed-digest"}, err
}

func (s *toolReleaseStore) SwitchProjectDraft(context.Context, catalog.Change) (string, error) {
	s.switches++
	return declarationID, nil
}

func TestToolReleaseContractDrift(t *testing.T) {
	const config = `[{"scope":"P","source_project":"producer","service":"audit","tool":"events","contract":"v1","input_schema":{"type":"object","properties":{"limit":{"type":"string"}}},"output_schema":{"type":"object"}}]`
	checks := 0
	registry, err := (*httpobs.Registry)(nil).WithTools(config, func(_ context.Context, tool httpobs.Tool, args json.RawMessage) (json.RawMessage, error) {
		if args != nil {
			t.Fatal("unexpected read")
		}
		checks++
		return nil, tool.CheckContract(tool.Input, tool.Output, json.RawMessage(`{"readOnlyHint":true}`))
	})
	if err != nil {
		t.Fatal(err)
	}
	b := catalog.HTTPBinding{Dataset: "end", Service: "audit", Path: "/mcp-tools/producer/events", Contract: "v1"}
	store := &toolReleaseStore{draft: catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{b}}}
	d := Directory{Bindings: store, ObservationSources: registry, ProjectLookup: func(_ context.Context, id string) (infra.Registration, error) {
		return infra.Registration{Exists: true, Classified: true, MCP: id == "producer"}, nil
	}}
	checkPublishedInputDrift(t, d)
	if checks != 0 {
		t.Fatal("capability lookup triggered discovery")
	}
	for _, rollback := range []bool{false, true} {
		body := `{"revision":1,"request_id":"new"}`
		if rollback {
			body = `{"revision":1,"request_id":"restore","expected_publication":"11111111-1111-1111-1111-111111111111","target_publication":"22222222-2222-2222-2222-222222222222"}`
		}
		r := d.withProject(httptest.NewRequest("POST", "/", strings.NewReader(body)))
		r.SetPathValue("project", "P")
		r.SetPathValue("definition", declarationID)
		r.Header.Set("Accept", "application/json")
		out := httptest.NewRecorder()
		if rollback {
			d.rollback(out, r)
		} else {
			d.publishProjectDraft(out, r)
		}
		var reply struct {
			Code  string
			Drift source.FieldDrift
		}
		if out.Code != 422 || json.Unmarshal(out.Body.Bytes(), &reply) != nil || reply.Code != "mcp_contract_mismatch" ||
			reply.Drift.Dataset != "end" || reply.Drift.Field != "input_schema" || reply.Drift.Column != "limit" ||
			reply.Drift.Expected != "integer" || reply.Drift.Actual != "string" || !strings.Contains(out.Body.String(), "limit") {
			t.Errorf("rollback=%t status=%d %s", rollback, out.Code, out.Body)
		}
	}
	if checks != 2 || store.switches != 0 {
		t.Fatal(checks, store.switches)
	}
}

func checkPublishedInputDrift(t *testing.T, d Directory) {
	t.Helper()
	out, _ := requestProjectRead(t, d, "publications/"+declarationID+"/source-capabilities", `{"datasets":["end"]}`)
	var reply struct{ Items []capabilityRow }
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &reply) != nil || len(reply.Items) != 1 {
		t.Fatal(out.Code, out.Body)
	}
	row := reply.Items[0]
	if row.Binding != "fixed-id" || row.Digest != "fixed-digest" || row.Operations["snapshot"].Code != "snapshot_unsupported" {
		t.Fatal(row)
	}
	for _, name := range []string{"observations", "elapsed"} {
		decision := row.Operations[name]
		if decision.Supported || decision.Code != "mcp_contract_mismatch" || decision.Field != "input_schema" || !strings.Contains(decision.Message, "limit") {
			t.Fatal(name, decision)
		}
	}
}
