package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
)

func TestSourceStartup(t *testing.T) {
	for _, key := range []string{"WATER_CLIENTS", "WATER_INFRA_URL", "WATER_HTTP_SOURCES", "WATER_ES_SOURCES", "WATER_PG_SOURCES", "WATER_ANALYTICS_DSN", "WATER_MCP_SOURCES"} {
		t.Setenv(key, "")
	}
	const endpoint = `{"scope":"P","service":"east","url":"http://127.0.0.1:1/events","contract":"v1"}`
	const es = `{"scope":"P","source_ref":"logs","resource_ref":"raw","version":"v1","index":"raw","url":"http://127.0.0.1:1"}`
	const pg = `{"scope":"P","source_ref":"pg","resource_ref":"raw","version":"v1","schema":"public","relation":"events"}`
	for key, item := range map[string]string{"WATER_HTTP_SOURCES": endpoint, "WATER_ES_SOURCES": es} {
		t.Setenv(key, "["+item+","+item+"]")
		if _, _, err := configureClients("P", strings.Repeat("x", 32)); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Fatal(key, err)
		}
		t.Setenv(key, "["+item+"]")
	}
	_, d, err := configureClients("P", strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	const dsn = "host=127.0.0.1 port=1 dbname=analytics user=test sslmode=disable"
	t.Setenv("WATER_ANALYTICS_DSN", dsn)
	t.Setenv("WATER_PG_SOURCES", "["+pg+","+pg+"]")
	if _, _, err := openCounts("metadata"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatal(err)
	}
	t.Setenv("WATER_PG_SOURCES", "["+pg+"]")
	if _, _, err := openCounts(dsn); err == nil {
		t.Fatal("accepted metadata connection")
	}
	counts, closeDB, err := openCounts("metadata")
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
