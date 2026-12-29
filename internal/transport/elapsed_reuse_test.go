package transport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
)

func TestElapsedSharesSourceReadOnlyWithinRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, `{"object_id":"R","existence":"present","items":[{"record_id":"a","object_id":"R","revision":1,"occurred_at_us":1,"available_at_us":1,"retracted":false}],"coverage":{"complete":true}}`)
	}))
	defer srv.Close()
	reg, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"shared","contract":"v1","url":%q}]`, srv.URL+"/events"))
	if err != nil {
		t.Fatal(err)
	}
	d := Directory{ObservationSources: reg}
	if err := d.ConfigureSources(); err != nil {
		t.Fatal(err)
	}
	q := source.Query{ObjectID: "R", StartUS: 0, EndUS: 10, AsOfUS: 11, Limit: 200}
	spec := catalog.ElapsedSpec{Start: "a", End: "b"}
	for want := int32(1); want <= 2; want++ {
		read := d.elapsedRead(t.Context(), "P", q)
		got := evaluateElapsed(spec, q, func(dataset string) elapsedSide {
			binding := catalog.HTTPBinding{Dataset: dataset, Service: "shared", Path: "/events", Contract: "v1"}
			b, err := binding.SourceBinding()
			if err != nil {
				t.Error(err)
			}
			return read(elapsedSide{Dataset: dataset, Binding: "binding-" + dataset}, b)
		})
		if calls.Load() != want || got.Elapsed == nil || *got.Elapsed != 0 || got.Start.Binding != "binding-a" || got.End.Binding != "binding-b" {
			t.Fatal(calls.Load(), got)
		}
	}
}
