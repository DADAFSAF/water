package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// This table is deliberately independent of lookup: swapping two operation IDs
// in the command map must fail even if both operations remain in OpenAPI.
func TestCLIHTTPBindings(t *testing.T) {
	const root = "/v1/projects/P/"
	const def = root + "definitions/D/"
	const pub = root + "publications/V/"
	cases := []struct{ line, method, path string }{
		{"contract", "GET", "/openapi.json"},
		{"catalog P cursor --limit 2", "GET", root + "elapsed-publications?before=cursor&limit=2"},
		{"model show P code", "GET", root + "definitions/code/draft"},
		{"model import P code", "POST", root + "definitions/code/draft"},
		{"model capabilities P", "POST", root + "source-capabilities"},
		{"model published-capabilities P V", "POST", pub + "source-capabilities"},
		{"model preview P code", "POST", root + "definitions/code/draft/elapsed"},
		{"model preview-observations P code data", "POST", root + "definitions/code/draft/observations/data"},
		{"model publish P D", "POST", def + "publications"},
		{"model history P D cursor", "GET", def + "history?before=cursor"},
		{"model inspect P D V", "GET", def + "history/V"},
		{"model rollback P D", "POST", def + "rollback"},
		{"template generate P", "POST", root + "sql-templates/generate"},
		{"template preview P", "POST", root + "sql-templates/preview"},
		{"endpoints preview P 1 0", "POST", root + "modules/1/endpoint-imports"},
		{"endpoints import P 1 0", "POST", root + "modules/1/endpoint-imports"},
		{"query", "POST", "/v1/queries"},
		{"query --mode timeline", "POST", "/v1/timeline"},
		{"query --mode member-sum", "POST", "/v1/queries/member-sum"},
		{"query --mode property-history", "POST", "/v1/queries/property-history"},
		{"query --mode current-elapsed P D", "POST", def + "elapsed"},
		{"query --mode elapsed P V", "POST", pub + "elapsed"},
		{"query --mode analysis P V data", "POST", pub + "analysis/data"},
		{"query --mode published-member-sum P V data", "POST", pub + "member-sums/data"},
		{"query --mode snapshot P V data", "POST", pub + "snapshots/data"},
		{"query --mode current-observations P D data", "POST", def + "observations/data"},
		{"query --mode observations P V data", "POST", pub + "observations/data"},
		{"query --mode count P D data", "POST", def + "counts/data"},
		{"query --mode published-count P V data", "POST", pub + "counts/data"},
		{"query --mode sql-results P D data", "POST", def + "sql-results/data"},
		{"query --mode details P D data", "POST", def + "counts/data/details"},
		{"analyze P D data", "POST", def + "counts/data/trend"},
		{"run start retry", "POST", "/v1/tasks/evolution"},
		{"run show job", "GET", "/v1/runs/job"},
		{"run cancel job", "POST", "/v1/runs/job/cancel"},
	}
	if len(cases) != len(commands) {
		t.Fatalf("%d HTTP cases for %d commands", len(cases), len(commands))
	}
	for _, tc := range cases {
		t.Run(tc.line, func(t *testing.T) { checkCommandHTTP(t, tc.line, tc.method, tc.path) })
	}
}

func checkCommandHTTP(t *testing.T, line, method, path string) {
	input := "{}"
	if line == "model preview-observations P code data" {
		input = `{"revision":2,"object_id":"order","start_us":0,"end_us":10,"as_of_us":20,"limit":2}`
	}
	if strings.HasPrefix(line, "endpoints ") {
		input = "openapi: 3.0.3\npaths: {/a: {get: {}}}"
	}
	status, result := 200, commandSample(line)
	switch line {
	case "model publish P D", "model rollback P D":
		status = 201
	case "run start retry":
		status, result = 202, `{"run_id":"job"}`
	case "run show job", "run cancel job":
		result = `{"run_id":"job","state":"cancelled"}`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := "Bearer fixture"
		if line == "contract" {
			auth = ""
		}
		if r.Method != method || r.URL.RequestURI() != path || r.Header.Get("Authorization") != auth || r.Header.Get("Accept") != "application/json" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
		}
		body, err := io.ReadAll(r.Body)
		if line == "model preview-observations P code data" && strings.TrimSpace(string(body)) != input {
			t.Errorf("changed draft preview request: %q", body)
		}
		wantsBody := method == "POST" && line != "run cancel job"
		if err != nil || (len(body) > 0) != wantsBody || (r.Header.Get("Content-Type") == "application/json") != wantsBody {
			t.Errorf("unexpected body: %q %v", body, err)
		}
		if line == "run start retry" && (r.Header.Get("Prefer") != "respond-async" || r.Header.Get("Idempotency-Key") != "retry") {
			t.Error("missing run headers")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, result)
	}))
	defer srv.Close()
	var out bytes.Buffer
	err := execute(strings.Fields(line), srv.URL, "fixture", strings.NewReader(input), &out, io.Discard)
	if err != nil || out.String() != result {
		t.Fatalf("result=%q err=%v", out.String(), err)
	}
}

// Fixed wire examples exercise the CLI boundary without regenerating the
// expected response from the runtime contract.
func commandSample(line string) string {
	samples := map[string]string{
		"model preview-observations":        `{"definition_id":"sample","draft_revision":2,"dataset":"events","source_ref":"east","version":"v1","truncated":false,"page":{"object_id":"order","existence":"present","items":[],"coverage":{"complete":true}}}`,
		"contract":                          `{"openapi":"3.1.0","info":{},"paths":{}}`,
		"catalog":                           `{"items":[]}`,
		"model show":                        `{"definition_id":"sample","scope":"sample","revision":1,"yaml":"sample","http":[]}`,
		"model import":                      `{"definition_id":"sample","revision":1}`,
		"model capabilities":                `{"project_id":"P","publication_id":"","items":[]}`,
		"model published-capabilities":      `{"project_id":"P","publication_id":"V","items":[]}`,
		"model preview":                     `{"object_id":"sample","start_us":1,"end_us":1,"as_of_us":1,"elapsed_us":1,"start":{},"end":{},"definition_id":"sample","draft_revision":1,"elapsed_unit":"sample","elapsed_value":"sample"}`,
		"model publish":                     `{"publication_id":"sample"}`,
		"model history":                     `{"items":[]}`,
		"model inspect":                     `{"publication_id":"sample","version_id":"sample","revision":1,"active":false,"action":"sample","effective_from_us":1,"scope":"sample","compatible":false,"declaration":{},"http":[]}`,
		"model rollback":                    `{"publication_id":"sample","version_id":"sample","active_revision":1}`,
		"template generate":                 `{"generated_sql":"sample"}`,
		"template preview":                  `{"publication_id":"sample","dataset":"sample","fields":[],"rows":[]}`,
		"endpoints preview":                 `{"applied":false,"conflicts":1,"items":[]}`,
		"endpoints import":                  `{"applied":false,"conflicts":1,"items":[]}`,
		"query":                             `{"origin":"sample","subject":{},"as_of":"sample","facts":[]}`,
		"query --mode timeline":             `{"Subject":{},"At":"sample","IDs":[],"Rounds":[],"Coverage":{}}`,
		"query --mode member-sum":           `{"snapshot_id":"sample","measure":"sample","unit":"sample","membership_at_us":1,"sample_at_us":1,"as_of_us":1,"relations_complete":false,"links":[],"samples":[],"origin":"sample","expected":1,"valid":1,"gaps":{},"total":"sample"}`,
		"query --mode property-history":     `{"subject":{},"property":{},"at_us":1,"as_of_us":1,"records":[],"origin":"sample","confirmed_changes":1,"fixed_conflict":false,"conflict":false,"current":"sample","explicit_null":false,"state_evidence":[]}`,
		"query --mode current-elapsed":      `{"publication_id":"sample","object_id":"sample","start_us":1,"end_us":1,"as_of_us":1,"elapsed_us":1,"start":{},"end":{},"elapsed_unit":"sample","elapsed_value":"sample"}`,
		"query --mode elapsed":              `{"publication_id":"sample","object_id":"sample","start_us":1,"end_us":1,"as_of_us":1,"elapsed_us":1,"start":{},"end":{},"elapsed_unit":"sample","elapsed_value":"sample"}`,
		"query --mode analysis":             `{"project_id":"sample","publication_id":"sample","binding_id":"sample","binding_digest":"sample","dataset":"sample","service":"sample","contract":"sample","report":{}}`,
		"query --mode published-member-sum": `{"snapshot_id":"sample","measure":"sample","unit":"sample","membership_at_us":1,"sample_at_us":1,"as_of_us":1,"relations_complete":false,"links":[],"samples":[],"origin":"sample","expected":1,"valid":1,"gaps":{},"total":"sample","project_id":"sample","publication_id":"sample","dataset":"sample","binding_id":"sample","binding_digest":"sample","service":"sample","contract":"sample"}`,
		"query --mode snapshot":             `{"object_id":"sample","publication_id":"sample","dataset":"sample","binding_id":"sample","binding_digest":"sample","service":"sample","contract":"sample","at_us":1,"as_of_us":1,"history_supported":false,"observation":{}}`,
		"query --mode current-observations": `{"publication_id":"sample","binding_id":"sample","binding_digest":"sample","dataset":"sample","service":"sample","contract":"sample","page":{},"queried_at_us":1,"as_of_us":1,"start_us":1,"end_us":1}`,
		"query --mode observations":         `{"publication_id":"sample","binding_id":"sample","binding_digest":"sample","dataset":"sample","service":"sample","contract":"sample","page":{}}`,
		"query --mode count":                `{"publication_id":"sample","binding_id":"sample","binding_digest":"sample","dataset":"sample","count":1,"coverage":{},"queried_at_us":1,"start_us":1,"end_us":1,"as_of_us":1}`,
		"query --mode published-count":      `{"publication_id":"sample","binding_id":"sample","binding_digest":"sample","dataset":"sample","count":1,"coverage":{},"queried_at_us":1,"start_us":1,"end_us":1,"as_of_us":1}`,
		"query --mode sql-results":          `{"publication_id":"sample","dataset":"sample","fields":[],"rows":[]}`,
		"query --mode details":              `{"start_us":1,"end_us":1,"queried_at_us":1,"as_of_us":1,"publication_id":"sample","dataset":"sample","page":1,"has_more":false,"rows":[]}`,
		"analyze":                           `{"publication_id":"sample","as_of_us":1,"time_zone":"sample","previous":{},"current":{},"dimensions":[]}`,
	}
	words := strings.Fields(line)
	for n := min(3, len(words)); n > 0; n-- {
		if body, ok := samples[strings.Join(words[:n], " ")]; ok {
			return body
		}
	}
	return ""
}
