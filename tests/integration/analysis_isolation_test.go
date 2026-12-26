//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/workflow"
)

type stateFixture struct {
	failure atomic.Value
	reads   [3]atomic.Int32
}

func stateAssertion(dataset, property string) map[string]any {
	value := map[string]any{"TypeCode": "label", "Text": dataset}
	if property == "mass" {
		value = map[string]any{"TypeCode": "quantity", "Unit": "kg", "Text": "02.00"}
	}
	return map[string]any{"id": property, "source": dataset, "name": property, "revision": 1, "evidence_ref": "ref-" + dataset,
		"occurred_at": "1970-01-01T00:00:00Z", "available_at": "1970-01-01T00:00:00Z",
		"subject": map[string]any{"Namespace": "demo", "TypeCode": "group", "Key": []any{map[string]string{"Name": "id", "Value": "G"}}}, "value": value}
}

func stateBatch(mode string) []any {
	status, mass := stateAssertion("second", "status"), stateAssertion("second", "mass")
	old := stateAssertion("second", "status")
	old["value"].(map[string]any)["Text"] = "old"
	status["revision"] = 2
	facts := []any{status, old, mass}
	alterStatus(mode, status)
	alterFactIdentity(mode, mass)
	alterMass(mode, mass)
	if mode == "same_revision" {
		facts = append(facts, stateAssertion("second", "status"))
	}
	return facts
}

func alterStatus(mode string, status map[string]any) {
	switch mode {
	case "missing_text":
		delete(status["value"].(map[string]any), "Text")
	case "empty_text":
		status["value"].(map[string]any)["Text"] = ""
	case "explicit_null":
		delete(status["value"].(map[string]any), "Text")
		status["value"].(map[string]any)["Null"] = true
	case "future_wire":
		status["available_at"] = "1970-01-01T00:00:00.000021Z"
		status["value"].(map[string]any)["Unit"] = nil
	case "future_text":
		status["available_at"] = "1970-01-01T00:00:00.000021Z"
		delete(status["value"].(map[string]any), "Text")
	case "bad_retraction":
		status["retracted"] = true
	case "withdraw":
		delete(status, "value")
		status["retracted"] = true
	}
}

func alterFactIdentity(mode string, mass map[string]any) {
	switch mode {
	case "blank":
		mass["id"] = " "
	case "blank_ref":
		mass["evidence_ref"] = " "
	case "no_time":
		delete(mass, "available_at")
	case "wrong_subject":
		mass["subject"].(map[string]any)["TypeCode"] = "foreign"
	case "blank_name":
		mass["name"] = " "
	case "zero_revision":
		mass["revision"] = 0
	case "missing_occurred":
		delete(mass, "occurred_at")
	case "source":
		mass["source"] = "third"
	}
}

func alterMass(mode string, mass map[string]any) {
	value := mass["value"].(map[string]any)
	switch mode {
	case "bad_wire_type":
		value["TypeCode"] = 42
	case "null_with_content":
		value["Null"] = true
	case "wrong_kind":
		delete(mass, "value")
		mass["target"] = mass["subject"]
	case "no_type":
		delete(value, "TypeCode")
	case "unit":
		value["Unit"] = "lb"
	case "null_unit":
		value["Unit"] = nil
	case "future":
		mass["available_at"] = "1970-01-01T00:00:00.000021Z"
		value["Unit"] = "lb"
	}
}

func (s *stateFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	dataset := q.Get("dataset")
	mode, _ := s.failure.Load().(string)
	facts := []any{stateAssertion(dataset, "status"), stateAssertion(dataset, "mass")}
	switch dataset {
	case "population":
		s.reads[0].Add(1)
	case "second":
		s.reads[1].Add(1)
		if mode == "timeout" {
			<-r.Context().Done()
			return
		}
		facts = stateBatch(mode)
	case "third":
		s.reads[2].Add(1)
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"project_id": "demo", "dataset": dataset, "contract": "v1", "binding_digest": q.Get("binding_digest"), "complete": true,
		"request": map[string]any{"object_id": "G", "start_us": 0, "end_us": 10, "at_us": 9, "as_of_us": 20, "time_role": "finish"},
		"facts":   facts, "rows": []any{map[string]any{"source": "meter", "record_id": "1", "revision": 1, "available_at_us": 5, "times_us": map[string]int{"finish": 5}, "entity_id": "A"}}})
}

func stateIsolationPlan() *workflow.Plan {
	return &workflow.Plan{Roles: []string{"finish"}, StateSources: []string{"second", "third"}, Steps: []workflow.Step{
		{ID: "status", Op: "state", Property: "status", Type: "label", Kind: "text", Authority: "second"},
		{ID: "mass", Op: "state", Property: "mass", Type: "quantity", Kind: "decimal", Unit: "kg"},
		{ID: "users", Op: "distinct"},
	}}
}

func TestPublishedStateIsolation(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		src := &stateFixture{}
		server := httptest.NewServer(src)
		defer server.Close()
		h, path, body := publishedFlowClient(t, store, stateIsolationPlan(), server.URL)
		for i, tc := range []struct{ mode, field string }{
			{"normal", ""},
			{"blank", "facts.id"},
			{"blank_ref", "facts.evidence_ref"},
			{"no_time", "facts.available_at"},
			{"wrong_subject", "facts.subject"},
			{"missing_text", "facts.value"},
			{"empty_text", ""},
			{"explicit_null", ""},
			{"future_text", ""},
			{"future_wire", ""},
			{"null_with_content", "facts.value"},
			{"blank_name", "facts.name"},
			{"zero_revision", "facts.revision"},
			{"missing_occurred", "facts.occurred_at"},
			{"bad_retraction", "facts.retracted"},
			{"wrong_kind", "facts.value"},
			{"no_type", "facts.value"},
			{"unit", "facts.value"},
			{"null_unit", "facts.value"},
			{"bad_wire_type", "facts.value"},
			{"source", "facts.source"},
			{"same_revision", "facts.revision"},
			{"future", ""},
			{"withdraw", ""},
			{"timeout", ""},
			{"restored", ""},
		} {
			t.Run(tc.mode, func(t *testing.T) {
				src.failure.Store(tc.mode)
				out := h.call(t, "query", "POST", path, body, 200)
				for j := range src.reads {
					if got := src.reads[j].Load(); got != int32(i+1) {
						t.Fatal(j, got)
					}
				}
				refs := out["state_sources"].([]any)
				first, last := refs[0].(map[string]any), refs[1].(map[string]any)
				if len(refs) != 2 || first["dataset"] != "second" || last["dataset"] != "third" || last["status"] != "complete" {
					t.Fatal(refs)
				}
				checkIsolatedState(t, out, tc.mode, tc.field != "" || tc.mode == "timeout")
				switch {
				case tc.mode == "timeout":
					if first["status"] != "timeout" || first["drift"] != nil {
						t.Fatal(first)
					}
				case tc.field != "":
					if first["status"] != "unavailable" {
						t.Fatal(first)
					}
					drift, ok := first["drift"].(map[string]any)
					if !ok || drift["field"] != tc.field || drift["dataset"] != "second" || drift["metric"] != "state" {
						t.Fatal(first)
					}
				case first["status"] != "complete":
					t.Fatal(first)
				}
			})
		}
	})
}

func checkIsolatedState(t *testing.T, out map[string]any, mode string, bad bool) {
	t.Helper()
	report := out["report"].(map[string]any)
	steps := report["steps"].([]any)
	if report["complete"] != !bad || steps[2].(map[string]any)["value"] != "1" {
		t.Fatal(report)
	}
	for i, raw := range steps[:2] {
		step := raw.(map[string]any)
		state := step["state"].(map[string]any)
		facts := state["Evidence"].([]any)
		missing := bad || mode == "withdraw" && i == 0 || mode == "future" && i == 1
		count := 3
		if missing {
			count = 2
		}
		if len(facts) != count || facts[0].(map[string]any)["source"] != "population" || facts[count-1].(map[string]any)["source"] != "third" {
			t.Fatal(state)
		}
		switch {
		case bad:
			if state["Value"] != nil || state["AuthorityUsed"] != "" || step["reason"] != "incomplete_state_sources" {
				t.Fatal(step)
			}
		case i == 1:
			if state["Conflict"] != false || state["Value"].(map[string]any)["Text"] != "2" {
				t.Fatal(step)
			}
		case missing:
			if state["Value"] != nil || step["reason"] != "state_conflict" {
				t.Fatal(step)
			}
		default:
			checkAuthority(t, mode, step, state, facts[1].(map[string]any))
		}
	}
}

func checkAuthority(t *testing.T, mode string, step, state, selected map[string]any) {
	t.Helper()
	text, rev := "second", float64(2)
	switch mode {
	case "empty_text", "explicit_null":
		text = ""
	case "future_text", "future_wire":
		text, rev = "old", 1
	}
	value, ok := state["Value"].(map[string]any)
	if !ok || state["Conflict"] != true || state["AuthorityUsed"] != "second" || value["Text"] != text || value["Null"] != (mode == "explicit_null") || selected["revision"] != rev {
		t.Fatal(mode, state)
	}
	if (step["reason"] == "explicit_null") != (mode == "explicit_null") {
		t.Fatal(step)
	}
}
