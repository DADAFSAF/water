package registry_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/registry"
	"github.com/DADAFSAF/water/internal/workflow"
)

func TestMappedSnapshotOnly(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("view") != "snapshot" {
			t.Error("wrong operation")
		}
		_, _ = fmt.Fprint(w, `{"subject":"0007","latest":{"id":"seq","v":5,"label":"pending","seen":0,"unknown":true}}`)
	}))
	defer s.Close()
	web, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"s","contract":"v1","url":"%s/s","snapshots":"current","field_roles":{"latest":"snapshot","subject":"object_id","latest.id":"record_id","latest.v":"revision","latest.label":"state","latest.seen":"available_at_us"}}]`, s.URL))
	if err != nil {
		t.Fatal(err)
	}
	readers, err := registry.New(registry.HTTP(web))
	if err != nil {
		t.Fatal(err)
	}
	h := catalog.HTTPBinding{Dataset: "facts", Service: "s", Contract: "v1", Path: "/s", Projection: &catalog.Projection{Operation: "snapshot", Records: catalog.KeyPath{"latest"}, Envelope: map[string]catalog.KeyPath{"object_id": {"subject"}}, Fields: map[string]catalog.KeyPath{"record_id": {"id"}, "revision": {"v"}, "state": {"label"}, "available_at_us": {"seen"}}}}
	b, err := h.SourceBinding()
	if err != nil {
		t.Fatal(err)
	}
	for op, decision := range readers.Capabilities("P", b) {
		if decision.Supported != (op == "snapshot") {
			t.Fatal(op, decision)
		}
	}
	r, err := readers.Snapshot("P", b, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.ReadSnapshot(t.Context(), source.SnapshotQuery{ObjectID: "0007"})
	if err != nil || got.Observation == nil || got.Observation.Observed != nil || got.Observation.Revision != 5 || got.Observation.State != "pending" {
		t.Fatal(got, err)
	}
}

func TestMappedHistoryClock(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, `{"subject":"007","latest":{"id":"seq","v":5,"label":"ok","seen":3,"at":0}}`)
	}))
	defer srv.Close()
	web, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"s","contract":"v1","url":"%s/s","snapshots":"history","analysis":true,"field_roles":{"latest":"snapshot","subject":"object_id","latest.id":"record_id","latest.v":"revision","latest.label":"state","latest.seen":"available_at_us","latest.at":"observed_at_us"}}]`, srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	readers, err := registry.New(registry.HTTP(web))
	if err != nil {
		t.Fatal(err)
	}
	h := catalog.HTTPBinding{Dataset: "facts", Service: "s", Contract: "v1", Path: "/s", Projection: &catalog.Projection{Operation: "snapshot", Records: catalog.KeyPath{"latest"}, Envelope: map[string]catalog.KeyPath{"object_id": {"subject"}}, Fields: map[string]catalog.KeyPath{"record_id": {"id"}, "revision": {"v"}, "state": {"label"}, "available_at_us": {"seen"}}}}
	b, err := h.SourceBinding()
	if err != nil {
		t.Fatal(err)
	}
	if ops := readers.Capabilities("P", b); !ops["snapshot"].Supported || ops["history"].Code != "history_unsupported" {
		t.Fatal(ops)
	}
	if _, err := readers.Snapshot("P", b, true); !errors.Is(err, source.ErrSnapshotHistoryUnsupported) {
		t.Fatal(err)
	}
	raw := assertOnlySnapshot(t, web, h)
	r, err := readers.Snapshot("P", b, false)
	if err != nil {
		t.Fatal(err)
	}
	q := source.SnapshotQuery{ObjectID: "007", AsOfUS: 3}
	got, err := r.ReadSnapshot(t.Context(), q)
	if err != nil || got.History || got.Observation == nil || got.Observation.Observed != nil || calls.Load() != 1 {
		t.Fatal(got, err, calls.Load())
	}
	h.Projection.Fields["observed_at_us"] = catalog.KeyPath{"at"}
	b, err = h.SourceBinding()
	if err != nil {
		t.Fatal(err)
	}
	if !readers.Capabilities("P", b)["history"].Supported {
		t.Fatal("history clock ignored")
	}
	history, err := readers.Snapshot("P", b, true)
	if err != nil {
		t.Fatal(err)
	}
	q.AtUS = new(int64)
	if _, err := raw.ReadSnapshot(t.Context(), q); !errors.Is(err, source.ErrSnapshotHistoryUnsupported) || calls.Load() != 1 {
		t.Fatal("resolved snapshot adopted later mapping", err, calls.Load())
	}
	got, err = history.ReadSnapshot(t.Context(), q)
	if err != nil || !got.History || got.Observation == nil || got.Observation.Observed == nil || *got.Observation.Observed != 0 || calls.Load() != 2 {
		t.Fatal(got, err, calls.Load())
	}
}

func assertOnlySnapshot(t *testing.T, web *httpobs.Registry, h catalog.HTTPBinding) source.SnapshotReader {
	t.Helper()
	raw, err := web.Resolve("P", h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Read(t.Context(), source.Query{ObjectID: "007", EndUS: 1, Limit: 10}); !errors.Is(err, source.ErrObservationUnsupported) {
		t.Fatal(err)
	}
	if _, err := web.ReadAnalysis(t.Context(), "P", catalog.PublishedHTTPBinding{HTTPBinding: h}, workflow.Request{}); !errors.Is(err, httpobs.ErrUnconfigured) {
		t.Fatal(err)
	}

	return raw.(source.SnapshotReader)
}
