package transport

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/task"
)

func runEvolution(t *testing.T, body, clientName string, status int) string {
	t.Helper()
	clients := []Client{{Name: "task", Scope: "fixed", Evolution: true}, {Name: "old", Scope: "fixed", Queries: true, Timeline: true}}
	h := TaskRoutes(missing{t}, nil, clients, yi.ApplyContext)
	r := httptest.NewRequest("POST", "/v1/tasks/evolution", strings.NewReader(body))
	r = WithClient(r, clientName)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestEvolutionReplay(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	clientName := "task"
	runEvolution(t, body, "old", 403)
	runEvolution(t, strings.Replace(body, `"window_start_us": 0`, `"window_start_us": null`, 1), clientName, 422)
	runEvolution(t, strings.Replace(body, `"initial_state": "A"`, `"initial_state": "unknown"`, 1), clientName, 422)
	runEvolution(t, body, "", 403)
	runEvolution(t, body+"{}", clientName, 400)
	runEvolution(t, `{"publication":"00000000-0000-0000-0000-000000000001"}`, clientName, 404)
	old := strings.Replace(body, `"as_of_us": 40`, `"as_of_us": 39`, 1)
	earlier := runEvolution(t, old, clientName, 200)
	var result task.Result
	if json.Unmarshal([]byte(earlier), &result) != nil || result.Final != "B" || len(result.Applied) != 1 ||
		result.Applied[0].ID != "enter" || strings.Contains(earlier, "return") {
		t.Fatal(earlier)
	}
	current := runEvolution(t, body, clientName, 200)
	if json.Unmarshal([]byte(current), &result) != nil || result.Final != "A" || len(result.Applied) != 2 ||
		result.Applied[0].ID != "enter" || result.Applied[1].ID != "return" {
		t.Fatal(current)
	}
	want, err := os.ReadFile("../../doc/external/evolution-response.json")
	var expected task.Result
	if err != nil || json.Unmarshal(want, &expected) != nil || result.Provenance == nil || expected.Provenance == nil {
		t.Fatalf("missing provenance %v", err)
	}
	// Test binaries may omit module dependency metadata.
	if result.Provenance.AlgorithmVersion == "water/evolution/v1;yi@unknown" {
		expected.Provenance.AlgorithmVersion = result.Provenance.AlgorithmVersion
	}
	if !reflect.DeepEqual(result, expected) {
		t.Fatalf("example mismatch: %v %s", err, current)
	}
	if runEvolution(t, old, clientName, 200) != earlier {
		t.Fatal("cutoff replay changed")
	}
}

func TestEvolutionSelection(t *testing.T) {
	t.Parallel()
	const prefix = `{"definition":"namespace: demo\nsubject: item\nidentity: [key]\naxis: phase\nstart: A\ntarget: B",
 "values":["x"],"initial_state":"A","as_of_us":40,"window_start_us":0,"window_end_us":30,"changes":[`
	const a = `{"id":"z","revision":1,"from":"A","to":"B","occurred_at_us":0,"available_at_us":0}`
	const b = `{"id":"a","revision":1,"from":"B","to":"A","occurred_at_us":20,"available_at_us":30}`
	const same = `{"id":"a","revision":1,"from":"B","to":"A","occurred_at_us":0,"available_at_us":30}`
	const withdrawal = `{"id":"z","revision":2,"available_at_us":40,"retracted":true}`
	const moved = `{"id":"z","revision":2,"from":"A","to":"B","occurred_at_us":30,"available_at_us":40}`
	for _, tc := range []struct {
		changes string
		status  int
		want    string
	}{
		{strings.Replace(same, `"id":`, `"position":1,"order_scope":"src","id":`, 1) + "," + strings.Replace(a, `"id":`, `"position":0,"order_scope":"src","id":`, 1), 200, `"final_state":"A"`},
		{"", 200, `"applied":[]`},
		{strings.Replace(a, `"available_at_us":0`, `"available_at_us":41`, 1) + "," + a, 200, `"final_state":"B"`},
		{a + "," + a, 200, `"final_state":"B"`},
		{moved + "," + a, 200, `"reason":"outside_window"`},
		{a + "," + withdrawal, 200, `"reason":"retracted"`},
		{b + "," + withdrawal + "," + a, 422, `"broken_chain"`},
		{a + "," + same, 422, `"ambiguous_time_order"`},
		{same + "," + b, 422, `"duplicate_change_conflict"`},
		{strings.Replace(a, `"occurred_at_us":0,`, "", 1), 422, `"missing_time_evidence"`},
		{strings.Replace(a, `"from":"A"`, `"snapshot":true`, 1), 400, "invalid request"},
	} {
		out := runEvolution(t, prefix+tc.changes+"]}", "task", tc.status)
		if !strings.Contains(out, tc.want) || tc.status != 200 && strings.Contains(out, "applied") {
			t.Fatalf("expected %s: %s", tc.want, out)
		}
	}
}

func TestDeclaredIntermediateStates(t *testing.T) {
	clientName := "task"
	raw, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(raw), `"from":"B","to":"A"`, `"from":"C","to":"B"`, 1)
	body = strings.Replace(body, `"from":"A","to":"B"`, `"from":"A","to":"C"`, 1)
	runEvolution(t, body, clientName, 422)
	body = strings.Replace(body, "target: B", `target: B\nstates: [A, C, B]`, 1)
	var got task.Result
	if err = json.Unmarshal([]byte(runEvolution(t, body, clientName, 200)), &got); err != nil || got.Final != "B" || len(got.Applied) != 2 || got.IntervalStates == nil || got.IntervalStates.Start != "A" || got.IntervalStates.Target != "B" {
		t.Fatal(err, got)
	}
	noAxis := strings.Replace(body, `\naxis: phase\nstart: A\ntarget: B\nstates: [A, C, B]`, "", 1)
	runEvolution(t, noAxis, clientName, 422)
}

func TestEvolutionSourceFailurePreservesCode(t *testing.T) {
	for _, code := range []string{"source_unavailable", "history_limit_exceeded", "invalid_track_coverage"} {
		r := httptest.NewRequest("POST", "/v1/tasks/evolution", nil)
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		if !sourceFailure(w, r, code) || w.Code != 503 || !strings.Contains(w.Body.String(), `"code":"`+code+`"`) {
			t.Fatalf("%s: %d %s", code, w.Code, w.Body.String())
		}
	}
}
