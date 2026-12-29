//go:build integration

package integration

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/source/registry"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

func TestHTTPReaderContracts(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if q.Get("object_id") != "0001" {
			t.Error(q)
		}
		switch {
		case q.Get("view") == "snapshot":
			if q.Get("at_us") != "36060000000" {
				t.Error(q)
			}
			if q.Get("as_of_us") == "36120000000" {
				_, _ = fmt.Fprint(w, `{"object_id":"0001","observation":null}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"object_id":"0001","observation":{"record_id":"001","revision":1,"state":"up","observed_at_us":36000000000,"available_at_us":36180000000}}`)
		case q.Get("cursor") == "step":
			_, _ = fmt.Fprint(w, `{"object_id":"0001","existence":"present","coverage":{"complete":true},"items":[{"object_id":"0001","record_id":"002","revision":2,"occurred_at_us":1,"available_at_us":1,"retracted":false}]}`)
		default:
			_, _ = fmt.Fprint(w, `{"object_id":"0001","existence":"present","coverage":{"complete":true},"items":[{"object_id":"0001","record_id":"001","revision":1,"occurred_at_us":0,"available_at_us":0,"retracted":false}],"next_cursor":"step"}`)
		}
	}))
	defer srv.Close()
	reg, err := httpobs.NewRegistry(fmt.Sprintf(`[{"scope":"P","service":"svc","url":"%[1]s/history","contract":"v1","snapshots":"history"},{"scope":"P","service":"svc","url":"%[1]s/current","contract":"v1","snapshots":"current"}]`, srv.URL))
	requireDirectorySQL(t, err)
	sources, err := registry.New(registry.HTTP(reg))
	requireDirectorySQL(t, err)
	b := catalog.HTTPBinding{Dataset: "events", Service: "svc", Path: "/history", Contract: "v1"}
	binding, err := b.SourceBinding()
	requireDirectorySQL(t, err)
	obs, err := sources.Observation("P", binding)
	requireDirectorySQL(t, err)
	observationContract(t, obs, false)
	snap, err := sources.Snapshot("P", binding, true)
	requireDirectorySQL(t, err)
	snapshotContract(t, snap)
	b.Path = "/current"
	binding, err = b.SourceBinding()
	requireDirectorySQL(t, err)
	ops := sources.Capabilities("P", binding)
	if !ops["snapshot"].Supported || ops["history"].Code != "history_unsupported" || ops["aggregate"].Supported || calls.Load() != 4 {
		t.Fatal(ops, calls.Load())
	}
}

func TestESReaderContracts(t *testing.T) {
	for _, project := range []string{"P", "Q"} {
		t.Run(project, func(t *testing.T) {
			var calls atomic.Int32
			prefix := strings.ToLower(project) + "_"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					After []any `json:"search_after"`
					Query json.RawMessage
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || !strings.Contains(string(body.Query), fmt.Sprintf(`"%sproject":"%s"`, prefix, project)) {
					t.Error("missing scope")
				}
				var hits []any
				for i, id := range []string{"001", "002"} {
					if i == 0 && len(body.After) > 0 {
						continue
					}
					fields := map[string]any{prefix + "project": []string{project}, prefix + "object": []string{"0001"}, prefix + "row": []string{id}, prefix + "occurred": []int{i}, prefix + "available": []int{i}, prefix + "revision": []int{i + 1}, prefix + "message": []string{"same"}}
					hits = append(hits, map[string]any{"sort": []any{i, id}, "fields": fields})
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"timed_out": false, "_shards": map[string]int{"failed": 0}, "hits": map[string]any{"hits": hits}}); err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			reg, err := elasticsearch.NewRegistry(fmt.Sprintf(`[{"scope":%q,"source_ref":"es","resource_ref":"attempts","version":"v1","url":%q,"live_paging":true,"index":"attempts"}]`, project, srv.URL))
			requireDirectorySQL(t, err)
			sources, err := registry.New(registry.Elasticsearch(reg))
			requireDirectorySQL(t, err)
			b := attemptDataset()
			for k, v := range b.Fields {
				b.Fields[k] = prefix + v
			}
			binding, err := b.SourceBinding()
			requireDirectorySQL(t, err)
			ops := sources.Capabilities(project, binding)
			if ops["snapshot"].Supported || ops["history"].Supported || ops["aggregate"].Supported || ops["elapsed"].Supported || !ops["observations"].Supported || calls.Load() != 0 {
				t.Fatal(ops)
			}
			obs, err := sources.Observation(project, binding)
			requireDirectorySQL(t, err)
			observationContract(t, obs, true)
			b.Fields["record_id"] = map[string]string{"P": "q_row", "Q": "p_row"}[project]
			wrong, err := reg.Resolve(project, b)
			requireDirectorySQL(t, err)
			page, err := wrong.Read(t.Context(), source.Query{ObjectID: "0001", StartUS: 0, EndUS: 10, AsOfUS: 5, Limit: 1})
			var drift *source.FieldDrift
			if !errors.As(err, &drift) || drift.Column != b.Fields["record_id"] || len(page.Items) != 0 || calls.Load() != 3 {
				t.Fatal("wrong physical mapping", err, page, calls.Load())
			}
		})
	}
}

func TestPGReaderContracts(t *testing.T) {
	withCatalog(t, func(t *testing.T, db *sql.DB, _ postgres.Store) {
		var schema string
		requireDirectorySQL(t, db.QueryRow("SELECT current_schema()").Scan(&schema))
		_, err := db.Exec(`CREATE TABLE facts AS SELECT 'P'::text project,(CASE WHEN i>80 THEN 2 ELSE 1 END)::bigint occurred,2::bigint available,
(CASE WHEN i>60 THEN 2 ELSE 1 END)::bigint module,i<=80 AS known,i<=10 AS failed FROM generate_series(1,100) i;
CREATE TABLE progress(project_id text,window_start_us bigint,window_end_us bigint,available_at_us bigint,watermark_us bigint,required_partitions text[],ready_partitions text[]);
INSERT INTO progress VALUES ('P',0,3,3,3,'{a,b}','{a,b}');`)
		requireDirectorySQL(t, err)
		reg, err := pg.NewCountRegistry(db, fmt.Sprintf(`[{"scope":"P","source_ref":"pg","resource_ref":"facts","version":"v1","schema":%q,"relation":"facts","progress_relation":"progress"}]`, schema))
		requireDirectorySQL(t, err)
		b := catalog.DatasetBinding{Dataset: "requests", Adapter: "postgres", Source: "pg", Resource: "facts", DatasetMapping: catalog.DatasetMapping{Version: "v1", Fields: map[string]string{"project_id": "project", "occurred_at_us": "occurred", "available_at_us": "available", "module_id": "module", "outcome_known": "known", "outcome_failed": "failed"}}}
		reader, err := reg.Resolve("P", b)
		requireDirectorySQL(t, err)
		aggregateContract(t, reader)
		_, err = db.Exec("UPDATE progress SET ready_partitions='{a}'")
		requireDirectorySQL(t, err)
		page, err := reader.Aggregate(t.Context(), source.AggregateQuery{Project: "P", StartUS: 0, EndUS: 3, AsOfUS: 5})
		requireDirectorySQL(t, err)
		c := page.Coverage
		if c.Complete == nil || *c.Complete || len(c.MissingPartitions) != 1 || c.MissingPartitions[0] != "b" {
			t.Fatal(c)
		}
	})
}
