//go:build integration && console_smoke

package integration

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

// TestConsoleConfigurationSmoke drives the sibling Console against disposable Water storage.
func TestConsoleConfigurationSmoke(t *testing.T) {
	console := os.Getenv("WATER_SMOKE_CONSOLE_ROOT")
	if console == "" {
		t.Fatal("set WATER_SMOKE_CONSOLE_ROOT to the Console frontend directory")
	}
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		binary := buildCatalogWaterd(t, store)
		cli := buildConsoleCLI(t)
		spec, err := filepath.Abs("../../doc/external/openapi.json")
		requireDirectorySQL(t, err)
		sample := loadMallObservation(t)
		var unavailable atomic.Int32
		var unexpectedReads atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if code := int(unavailable.Load()); code != 0 {
				if r.URL.Path != "/infra/api/project-registrations/demo" {
					unexpectedReads.Add(1)
				}
				w.WriteHeader(code)
				return
			}
			if r.URL.Query().Get("view") == "analysis" {
				serveAnalysisFixture(w, r)
				return
			}
			sample.serveConsole(w, r)
		}))
		control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/missing":
				unavailable.Store(404)
			case "/offline":
				unavailable.Store(503)
			default:
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(204)
		}))
		defer control.Close()
		defer upstream.Close()
		binary.infraURL = upstream.URL
		binary.httpSources = consoleMallSources(t, upstream.URL)
		binary.workDir = t.TempDir()
		binary.directoryToken = rand.Text() + rand.Text()
		binary.withServer(t, "", func(s listingServer) {
			verifyCLIRun(t, cli, s)
			addr, err := url.Parse(s.base)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "node", "node_modules/@playwright/test/cli.js", "test", "--config", "water-live.config.mjs", "--workers", "1")
			cmd.Dir = console
			cmd.Env = append(consoleTestEnv(os.Environ()), "WATER_SMOKE_REGISTRY="+control.URL, "WATER_SMOKE_CLI="+cli, "WATER_SMOKE_CONTRACT="+spec, "WATER_LOCAL_PORT="+addr.Port(), "WATER_LOCAL_PROJECT=demo", "WATER_LOCAL_TOKEN="+s.token,
				"WATER_LOCAL_DIRECTORY_TOKEN="+binary.directoryToken, "WATER_SMOKE_PROJECT=demo", "PLAYWRIGHT_CHANNEL=msedge")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("Console browser integration: %v: %s", err, out)
			}
			t.Log(string(out))
			if unavailable.Load() != 503 || unexpectedReads.Load() != 0 {
				t.Fatalf("registry status %d, unexpected business reads %d", unavailable.Load(), unexpectedReads.Load())
			}
		})
	})
}

func consoleMallSources(t *testing.T, base string) string {
	t.Helper()
	var sources []map[string]any
	requireDirectorySQL(t, json.Unmarshal([]byte(mallSourceConfig(t, base)), &sources))
	for _, source := range sources {
		if source["url"] == base+"/receipt" {
			source["authoritative"] = true
			source["analysis"] = true
		}
	}
	data, err := json.Marshal(sources)
	requireDirectorySQL(t, err)
	return string(data)
}

func (m mallObservation) serveConsole(w http.ResponseWriter, r *http.Request) {
	object := r.URL.Query().Get("object_id")
	switch object {
	case "ORD-ABSENT", "ORD-UNKNOWN":
		existence := "unknown"
		if object == "ORD-ABSENT" && r.URL.Path == "/receipt" {
			existence = "absent"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object_id": object, "existence": existence,
			"items": []any{}, "coverage": map[string]bool{"complete": true},
		})
	case "ORD-TIMEOUT":
		if r.URL.Path == "/receipt" {
			<-r.Context().Done()
			return
		}
		m.Payment = json.RawMessage(strings.ReplaceAll(string(m.Payment), m.Object, object))
		m.Object = object
		m.serve(w, r)
	case "ORD-ZERO", "ORD-REVERSED", "ORD-REPEATED", "ORD-AMBIGUOUS", "ORD-CONFLICT":
		serveConsoleTiming(w, r, object)
	case "ORD-LATE", "ORD-RETRACTED":
		serveConsoleVisibility(w, r, object)
	default:
		m.serve(w, r)
	}
}

func serveConsoleVisibility(w http.ResponseWriter, r *http.Request, object string) {
	values := r.URL.Query()
	start, startErr := strconv.ParseInt(values.Get("start_us"), 10, 64)
	end, endErr := strconv.ParseInt(values.Get("end_us"), 10, 64)
	cutoff, cutoffErr := strconv.ParseInt(values.Get("as_of_us"), 10, 64)
	if startErr != nil || endErr != nil || cutoffErr != nil || start >= end {
		http.Error(w, "invalid observation window", http.StatusBadRequest)
		return
	}
	records := []source.Record{}
	switch r.URL.Path {
	case "/payment":
		payment := consoleMallRecord("pay-"+object, object, 1, 1796090400000000, 1796090401000000)
		if *payment.Available <= cutoff && *payment.Occurred >= start && *payment.Occurred < end {
			records = append(records, payment)
		}
	case "/receipt":
		records = consoleVisibleReceipts(object, start, end, cutoff)
	default:
		http.NotFound(w, r)
		return
	}
	complete := true
	_ = json.NewEncoder(w).Encode(source.Page{
		ObjectID: object, Existence: "present", Coverage: source.Coverage{Complete: &complete},
		Items: records,
	})
}

func consoleVisibleReceipts(object string, start, end, cutoff int64) []source.Record {
	id := "receipt-" + object
	// Descending revision order. A visible correction outside the window
	// suppresses every older revision, even if those rows are inside.
	revisions := []source.Record{
		consoleMallRecord(id, object, 4, 1796090399999999, 1796097602000000),
		consoleMallRecord(id, object, 3, 1796097600000000, 1796097601000000),
		consoleMallRecord(id, object, 2, 1796090580000000, 1796090700000000),
		consoleMallRecord(id, object, 1, 1796090520000000, 1796090640000000),
	}
	records := []source.Record{}
	if object == "ORD-RETRACTED" {
		withdrawal := consoleMallRecord(id, object, 3, 1796090580000000, 1796090760000000)
		withdrawal.Retracted = true
		revisions = append([]source.Record{withdrawal}, revisions[2:]...)
	}
	for _, record := range revisions {
		if *record.Available > cutoff {
			continue
		}
		if *record.Occurred < start || *record.Occurred >= end {
			if len(records) == 0 {
				break
			}
			continue
		}
		records = append(records, record)
		if record.Revision >= 3 && !record.Retracted {
			break
		}
	}
	slices.Reverse(records)
	return records
}

func consoleMallRecord(id, object string, revision int, occurred, available int64) source.Record {
	return source.Record{
		ID: id, ObjectID: object, Revision: revision, Occurred: &occurred, Available: &available,
	}
}

func serveConsoleTiming(w http.ResponseWriter, r *http.Request, object string) {
	occurred := int64(1796094000000000)
	var id string
	switch r.URL.Path {
	case "/payment":
		id = "pay-" + object
	case "/receipt":
		id = "receipt-" + object
		if object == "ORD-REVERSED" {
			occurred -= 1000000
		}
	default:
		http.NotFound(w, r)
		return
	}
	available := occurred + 1000000
	complete := true
	record := consoleMallRecord(id, object, 1, occurred, available)
	records := []source.Record{record}
	if r.URL.Path == "/receipt" {
		records = appendConsoleCandidate(records, record)
	}
	_ = json.NewEncoder(w).Encode(source.Page{
		ObjectID: object, Existence: "present", Coverage: source.Coverage{Complete: &complete},
		Items: records,
	})
}

func appendConsoleCandidate(records []source.Record, record source.Record) []source.Record {
	switch record.ObjectID {
	case "ORD-AMBIGUOUS":
		record.ID += "-other"
	case "ORD-CONFLICT":
		occurred := *record.Occurred + 500000
		record.Occurred = &occurred
	case "ORD-REPEATED":
	default:
		return records
	}
	return append(records, record)
}

func verifyCLIRun(t *testing.T, cli string, s listingServer) {
	t.Helper()
	sample, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	requireDirectorySQL(t, err)
	call := func(action, key string) map[string]any {
		cmd := exec.CommandContext(t.Context(), cli, "run", action, key)
		cmd.Env = append(consoleTestEnv(os.Environ()), "WATER_BASE_URL="+s.base, "WATER_TOKEN="+s.token)
		if action == "start" {
			cmd.Stdin = bytes.NewReader(sample)
		}
		out, err := cmd.Output()
		requireDirectorySQL(t, err)
		var value map[string]any
		requireDirectorySQL(t, json.Unmarshal(out, &value))
		return value
	}
	id, ok := call("start", "cli-replay")["run_id"].(string)
	if !ok || id == "" || call("start", "cli-replay")["run_id"] != id {
		t.Fatal("lost CLI receipt")
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		status := call("show", id)
		if status["state"] == "queued" || status["state"] == "running" {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		result, ok := status["result"].(map[string]any)
		if status["run_id"] != id || status["state"] != "succeeded" || !ok || result["final_state"] != "A" || result["as_of_us"] != float64(40) {
			t.Fatal(status)
		}
		return
	}
	t.Fatal("CLI evolution timed out")
}

func serveAnalysisFixture(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for key, want := range map[string]string{"project_id": "demo", "dataset": "confirmation", "contract": "v1", "object_id": "ORD-10482", "start_us": "0", "end_us": "10", "at_us": "8", "as_of_us": "15", "time_role": "occurred_at_us"} {
		if q.Get(key) != want {
			w.WriteHeader(400)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"project_id": "demo", "dataset": "confirmation", "contract": "v1", "binding_digest": q.Get("binding_digest"), "complete": true,
		"request": map[string]any{"object_id": "ORD-10482", "start_us": 0, "end_us": 10, "at_us": 8, "as_of_us": 15, "time_role": "occurred_at_us"},
		"rows":    []any{map[string]any{"record_id": "receipt-1", "source": "confirmation", "revision": 1, "entity_id": "ORD-10482", "available_at_us": 7, "times_us": map[string]int{"occurred_at_us": 6}, "values": map[string]any{}}},
	})
}
