//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/acceptance"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/storage/postgres"
)

type mallEndpoint struct{ module, endpoint string }
type mallEndpoints map[string]mallEndpoint

// Supply the identities from two independent catalog modules before the mock
// starts. An observed business endpoint is distinct from its read-only feed.
func attachMallEndpoints(t *testing.T, store postgres.Store, sample *mallObservation) mallEndpoints {
	t.Helper()
	directory := make(mallEndpoints)
	period := catalog.Period{From: time.Unix(0, 0)}
	for _, entry := range []struct {
		dataset string
		page    *json.RawMessage
	}{
		{"payment", &sample.Payment}, {"receipt", &sample.Receipt},
	} {
		module, err := store.CreateModule(t.Context(), catalog.Module{ProjectID: "demo", Name: entry.dataset, Period: period})
		requireDirectorySQL(t, err)
		endpoint, err := store.CreateEndpoint(t.Context(), "demo", catalog.Endpoint{ModuleID: module, Name: entry.dataset, Path: "/events/" + entry.dataset, Method: "POST", Period: period})
		requireDirectorySQL(t, err)
		ids := mallEndpoint{strconv.FormatInt(module, 10), strconv.FormatInt(endpoint, 10)}
		directory[entry.dataset] = ids
		var page source.Page
		requireDirectorySQL(t, json.Unmarshal(*entry.page, &page))
		if len(page.Items) != 1 {
			t.Fatal("expected one source record per side")
		}
		page.Items[0].ModuleID, page.Items[0].EndpointID = ids.module, ids.endpoint
		*entry.page, err = json.Marshal(page)
		requireDirectorySQL(t, err)
	}
	return directory
}

// Pin the release metadata using the directory API, never the result under test.
func pinMallSide(t *testing.T, s listingServer, pub string, side *acceptance.ExpectedSide, directory mallEndpoints) {
	t.Helper()
	path := mallRoot + "/publications/" + pub + "/bindings/" + side.Dataset
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.base+path, nil)
	requireDirectorySQL(t, err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	requireDirectorySQL(t, err)
	defer closeListingResponse(t, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("binding read failed: HTTP %d", resp.StatusCode)
	}
	var binding map[string]any
	requireDirectorySQL(t, json.NewDecoder(resp.Body).Decode(&binding))
	expected := "/" + side.Dataset
	if side.Reason == "missing_observation" {
		expected += "-v2"
	}
	if binding["dataset"] != side.Dataset || binding["path"] != expected || binding["service"] != side.Service || binding["contract"] != side.Contract {
		t.Fatal("published feed differs from the fixture")
	}
	side.Binding = mallIdentifier(t, binding, "binding_id")
	side.Digest = mallIdentifier(t, binding, "digest")
	if side.Record != nil {
		ids, ok := directory[side.Dataset]
		if !ok {
			t.Fatal("unknown observed endpoint")
		}
		side.Record.Module, side.Record.Endpoint = ids.module, ids.endpoint
	}
}
