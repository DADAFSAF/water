package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
)

type changedSnapshotTool struct{}

func (changedSnapshotTool) ReadSnapshot(context.Context, source.SnapshotQuery) (source.Snapshot, error) {
	raw := json.RawMessage(`{"type":"object"}`)
	tool := httpobs.Tool{Input: raw, Output: raw}
	return source.Snapshot{}, tool.CheckContract(raw, json.RawMessage(`{"type":"object","required":["private"]}`), json.RawMessage(`{"readOnlyHint":true}`))
}

func TestSnapshotContractFailure(t *testing.T) {
	for _, accept := range []string{"application/json", "text/plain"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.SetPathValue("dataset", "state")
		r.Header.Set("Accept", accept)
		deliverSnapshot(t.Context(), w, r, source.SnapshotQuery{}, snapshotResponse{}, changedSnapshotTool{})
		if w.Code != 502 || strings.Contains(w.Body.String(), "private") {
			t.Fatal(w.Code, w.Body)
		}
		if accept == "text/plain" {
			if strings.TrimSpace(w.Body.String()) != toolMessage("mcp_contract_mismatch") {
				t.Fatal(w.Body)
			}
			continue
		}
		var out struct {
			Code  string
			Drift source.FieldDrift
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Code != "mcp_contract_mismatch" || out.Drift.Dataset != "state" || out.Drift.Field != "output_schema" || out.Drift.Metric != "snapshot" {
			t.Fatal(err, out)
		}
	}
}
