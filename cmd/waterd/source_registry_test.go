package main

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
)

func TestSourceStartup(t *testing.T) {
	for _, key := range []string{"WATER_PERMISSIONS", "WATER_INFRA_URL", "WATER_HTTP_SOURCES", "WATER_ES_SOURCES", "WATER_PG_SOURCES", "WATER_ANALYTICS_DSN", "WATER_MCP_SOURCES"} {
		t.Setenv(key, "")
	}
	const endpoint = `{"scope":"P","service":"east","url":"http://127.0.0.1:1/events","contract":"v1"}`
	const es = `{"scope":"P","source_ref":"logs","resource_ref":"raw","version":"v1","index":"raw","url":"http://127.0.0.1:1"}`
	const pg = `{"scope":"P","source_ref":"pg","resource_ref":"raw","version":"v1","schema":"public","relation":"events"}`
	for key, item := range map[string]string{"WATER_HTTP_SOURCES": endpoint, "WATER_ES_SOURCES": es} {
		t.Setenv(key, "["+item+","+item+"]")
		_, d, err := testSettings(t).configureClients("P")
		cfg := testSettings(t)
		d.ObservationSources = cfg.networkObservationSources(d.ProjectLookup)
		d.SearchSources = cfg.searchSources()
		if err != nil || key == "WATER_HTTP_SOURCES" && d.ObservationSources != nil || key == "WATER_ES_SOURCES" && d.SearchSources != nil {
			t.Fatal(key, err)
		}
		t.Setenv(key, "["+item+"]")
	}
	_, d, err := testSettings(t).configureClients("P")
	cfg := testSettings(t)
	d.ObservationSources = cfg.networkObservationSources(d.ProjectLookup)
	d.SearchSources = cfg.searchSources()
	if err != nil {
		t.Fatal(err)
	}
	const dsn = "host=127.0.0.1 port=1 dbname=analytics user=test sslmode=disable"
	t.Setenv("WATER_ANALYTICS_DSN", dsn)
	t.Setenv("WATER_PG_SOURCES", "["+pg+","+pg+"]")
	if _, _, err := testSettings(t).openCounts("metadata"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatal(err)
	}
	t.Setenv("WATER_PG_SOURCES", "["+pg+"]")
	if _, _, err := testSettings(t).openCounts(dsn); err == nil {
		t.Fatal("accepted metadata connection")
	}
	counts, closeDB, err := testSettings(t).openCounts("metadata")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeDB)
	d.CountSources = counts
	if err := d.ConfigureSources(); err != nil {
		t.Fatal(err)
	}
	b := catalog.BoundDraft{Scope: "P", HTTP: []catalog.HTTPBinding{{Dataset: "rows", Service: "east", Path: "/events", Contract: "v1"}}}
	if err := d.ValidateSources(b); err != nil {
		t.Fatal(err)
	}
	b.Scope = "Q"
	if err := d.ValidateSources(b); !errors.Is(err, catalog.ErrInvalidBinding) {
		t.Fatal("accepted wrong scope", err)
	}
}

func TestDeferredSourceOpensOnlyOnUse(t *testing.T) {
	var opened, closed atomic.Int32
	load, stop := deferredSource("fixture", func() (*int, func(), error) {
		opened.Add(1)
		value := 7
		return &value, func() { closed.Add(1) }, nil
	})
	unused, stopUnused := deferredSource("unused", func() (*int, func(), error) {
		opened.Add(1)
		return new(int), func() { closed.Add(1) }, nil
	})
	if opened.Load() != 0 {
		t.Fatal("source opened during wiring")
	}
	first := load()
	if first == nil || *first != 7 || load() != first || opened.Load() != 1 {
		t.Fatal("source was not reused")
	}
	stopUnused()
	stop()
	if unused() != nil || opened.Load() != 1 || closed.Load() != 1 {
		t.Fatal("unexpected source open or close")
	}
}
