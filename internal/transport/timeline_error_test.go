package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

type failedTimelineStore struct{ err error }

func (s failedTimelineStore) Read(context.Context, string, string) (semantic.Definition, error) {
	return semantic.Definition{}, s.err
}

func TestTimelineDiagnostics(t *testing.T) {
	data, err := os.ReadFile("../../testdata/lifecycle/request.json")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		code, hint string
		edit       func(map[string]any, map[string]any, map[string]any)
	}{
		{"timeline_axis_missing", "axis", func(q, a, b map[string]any) { q["definition"] = "namespace: demo\nsubject: item\nidentity: [item_id]" }},
		{"timeline_identity_invalid", "identity", func(q, a, b map[string]any) { q["values"] = []string{""} }},
		{"timeline_at_missing", "at", func(q, a, b map[string]any) { delete(q, "at") }},
		{"timeline_definition_invalid", "YAML", func(q, a, b map[string]any) { q["definition"] = "private-invalid" }},
		{"timeline_event_id_missing", "events[1]", func(q, a, b map[string]any) { delete(b, "id") }},
		{"timeline_availability_missing", "available_at", func(q, a, b map[string]any) { delete(b, "available_at") }},
		{"timeline_occurrence_missing", "occurred_at", func(q, a, b map[string]any) { delete(b, "occurred_at") }},
		{"timeline_revision_invalid", "revision", func(q, a, b map[string]any) { b["revision"] = 0 }},
		{"timeline_state_unknown", "events[1]", func(q, a, b map[string]any) { b["state"] = "private-state"; b["occurred_at"] = "2026-01-01T09:00:00Z" }},
		{"timeline_revision_conflict", "不能消除", func(q, a, b map[string]any) {
			b["id"] = a["id"]
			v2 := map[string]any{}
			for k, v := range a {
				v2[k] = v
			}
			v2["revision"] = 2
			q["events"] = []any{v2, a, b}
		}},
		{"timeline_revision_conflict", "events[0] 与 events[2]", func(q, a, b map[string]any) { b["id"] = a["id"]; q["events"] = []any{a, a, b} }},
		{"timeline_sequence_ambiguous", "events[0] 与 events[1]", func(q, a, b map[string]any) { b["occurred_at"] = a["occurred_at"] }},
	}
	h := Handler(missing{t}, nil, "fixed", "secret")
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			var q map[string]any
			if err := json.Unmarshal(data, &q); err != nil {
				t.Fatal(err)
			}
			items := q["events"].([]any)
			tc.edit(q, items[0].(map[string]any), items[1].(map[string]any))
			verifyTimelineFailure(t, h, q, 422, tc.code, tc.hint)
		})
	}
}

func TestTimelineResolutionDiagnostics(t *testing.T) {
	const pub = "00000000-0000-0000-0000-000000000001"
	h := Handler(missing{t}, nil, "fixed", "secret")
	verifyTimelineFailure(t, h, map[string]any{}, 400, "timeline_definition_selection_invalid", "definition")
	verifyTimelineFailure(t, h, map[string]any{"unknown": 1}, 400, "timeline_request_invalid", "JSON")
	verifyTimelineFailure(t, h, map[string]any{"definition": strings.Repeat("x", 16385)}, 400, "timeline_definition_too_large", "16 KiB")
	verifyTimelineFailure(t, h, map[string]any{"publication": "bad"}, 400, "timeline_publication_invalid", "UUID")
	q := map[string]any{"publication": pub}
	verifyTimelineFailure(t, h, q, 404, "timeline_publication_not_found", "范围")
	verifyTimelineFailure(t, Handler(failedTimelineStore{context.DeadlineExceeded}, nil, "fixed", "secret"), q, 504, "timeline_definition_timeout", "超时")
	verifyTimelineFailure(t, Handler(failedTimelineStore{errors.New("private-db")}, nil, "fixed", "secret"), q, 503, "timeline_definition_unavailable", "存储")
	verifyTimelineFailure(t, h, map[string]any{"definition": "namespace: demo\nsubject: item\nidentity: [id]\naxis: p\nstart: A\ntarget: B", "as_of_us": nil}, 400, "timeline_cutoff_invalid", "as_of_us")
}

func verifyTimelineFailure(t *testing.T, h http.Handler, input any, status int, code, hint string) {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, media := range []string{"application/json", "text/plain"} {
		r := httptest.NewRequest("POST", "/v1/timeline", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer secret")
		r.Header.Set("Accept", media)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		raw := w.Body.String()
		if w.Code != status || w.Header().Get("X-Request-ID") == "" || strings.Contains(raw, "private-") || !strings.Contains(raw, hint) {
			t.Fatalf("%s status=%d body=%s", code, w.Code, raw)
		}
		if media == "text/plain" {
			if !strings.HasPrefix(raw, code+" ") {
				t.Fatal(raw)
			}
			continue
		}
		var got struct {
			Code, Message string
			Status        int
		}
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Code != code || got.Status != status || !strings.Contains(got.Message, hint) {
			t.Fatal(raw)
		}
	}
}

func TestTimelineUnknownErrorIsRedacted(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", "fixture")
		timelineInputFailure(w, r, errors.New("private-internal-detail"))
	})
	verifyTimelineFailure(t, h, nil, 422, "timeline_observations_invalid", "核对观测与定义")
}

func TestTimelineRejectNullSequence(t *testing.T) {
	data, err := os.ReadFile("../../testdata/lifecycle/request.json")
	if err != nil {
		t.Fatal(err)
	}
	var q map[string]any
	if err = json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	q["events"].([]any)[0].(map[string]any)["sequence"] = nil
	verifyTimelineFailure(t, Handler(missing{t}, nil, "fixed", "secret"), q, 400, "timeline_request_invalid", "JSON")
}
