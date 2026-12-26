package httpobs

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/workflow"
)

func TestFactVisibilityBeforeContent(t *testing.T) {
	const clock = `"available_at":"1970-01-01T00:00:00.000021Z"`
	for _, tc := range []struct{ name, field, payload string }{
		{"text type", "facts.value", `"value":{"Text":123}`},
		{"unit null", "facts.value", `"value":{"Text":"ok","Unit":null}`},
		{"invalid time", "facts.occurred_at", `"occurred_at":"bad"`},
		{"invalid flag", "facts.retracted", `"retracted":null`},
		{"revision type", "facts.revision", `"revision":"two"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stamp := `"occurred_at":"1970-01-01T00:00:00Z",`
			if tc.field == "facts.occurred_at" {
				stamp = ""
			}
			body := `{"facts":[{` + stamp + tc.payload + "," + clock + `}]}`
			for _, at := range []int64{20, 21, 20} {
				var wire analysisWire
				if err := decodeObservation(strings.NewReader(body), &wire); err != nil {
					t.Fatal(err)
				}
				got, err := wire.snapshot(time.UnixMicro(at))
				if at < 21 {
					if err != nil || got.Facts == nil || len(got.Facts) != 0 {
						t.Fatalf("future content affected snapshot: %v %+v", err, got.Facts)
					}
				} else {
					var drift *source.FieldDrift
					if !errors.As(err, &drift) || drift.Field != tc.field {
						t.Fatalf("wanted %s, got %#v", tc.field, drift)
					}
				}
			}
		})
	}
	var wire analysisWire
	if err := decodeObservation(strings.NewReader(`{"facts":[{`+clock+`,"value":{"Text":1,"text":2}}]}`), &wire); err == nil {
		t.Fatal("accepted a duplicate in a future fact")
	}
}

func TestRoleClockAfterRevisionSelection(t *testing.T) {
	const body = `{"complete":true,"rows":[
        {"source":"s","record_id":"r","entity_id":"A","revision":3,"available_at_us":22,"times_us":{"finish":0}},
        {"source":"s","record_id":"r","entity_id":"A","revision":2,"available_at_us":21,"times_us":{"finish":"broken"}},
        {"source":"s","record_id":"r","entity_id":"A","revision":1,"available_at_us":20,"times_us":{"finish":1}}]}`
	p := workflow.Plan{Roles: []string{"finish"}, Steps: []workflow.Step{{ID: "n", Op: "distinct"}}}
	d := semantic.Definition{Namespace: "P", Subject: "group", Identity: []string{"id"}}
	for _, tc := range []struct {
		cut int64
		rev int
	}{{20, 1}, {21, 0}, {22, 3}, {20, 1}} {
		t.Run(fmt.Sprint(tc.cut), func(t *testing.T) {
			var w analysisWire
			if err := decodeObservation(strings.NewReader(body), &w); err != nil {
				t.Fatal(err)
			}
			snapshot, err := w.snapshot(time.UnixMicro(tc.cut))
			if err != nil {
				t.Fatal(err)
			}
			q := workflow.Request{Object: "G", Start: new(int64(0)), End: new(int64(10)), At: new(int64(5)), Cutoff: &tc.cut, Role: "finish"}
			r, err := p.Run(t.Context(), d, q, snapshot)
			if tc.rev == 0 {
				var drift *source.FieldDrift
				if !errors.As(err, &drift) || drift.Field != "rows.times_us" || len(r.Results) > 0 {
					t.Fatalf("selected invalid clock: %#v", err)
				}
				return
			}
			if err != nil || len(r.Records) != 1 || r.Records[0].Revision != tc.rev || r.Results[0].Value.RatString() != "1" {
				t.Fatal(err, r)
			}
		})
	}
}

func TestWithdrawnClockAndConflictingReplay(t *testing.T) {
	const prefix = `{"complete":true,"rows":[{"source":"s","record_id":"r","entity_id":"A","revision":1,"available_at_us":1,"times_us":{"finish":1}},`
	const withdrawn = `{"source":"s","record_id":"r","revision":2,"available_at_us":2,"retracted":true,"times_us":"bad"}`
	p := workflow.Plan{Roles: []string{"finish"}, Steps: []workflow.Step{{ID: "n", Op: "distinct"}}}
	d := semantic.Definition{Namespace: "P", Subject: "group", Identity: []string{"id"}}
	q := workflow.Request{Object: "G", Start: new(int64(0)), End: new(int64(10)), At: new(int64(5)), Cutoff: new(int64(2)), Role: "finish"}
	for _, other := range []string{"bad", "different"} {
		var w analysisWire
		data := prefix + withdrawn + "," + strings.Replace(withdrawn, "bad", other, 1) + `]}`
		if err := decodeObservation(strings.NewReader(data), &w); err != nil {
			t.Fatal(err)
		}
		snapshot, err := w.snapshot(time.UnixMicro(*q.Cutoff))
		if err != nil {
			t.Fatal(err)
		}
		r, err := p.Run(t.Context(), d, q, snapshot)
		if other == "different" {
			if err == nil {
				t.Fatal("lost conflicting revision")
			}
			continue
		}
		if err != nil || !r.Complete || len(r.Records) != 0 || r.Results[0].Value.Sign() != 0 {
			t.Fatal(err, r)
		}
	}
}
