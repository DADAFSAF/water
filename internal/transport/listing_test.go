package transport

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/core/timeline"
	"github.com/DADAFSAF/water/internal/task"
)

func listingFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/lifecycle/listing-" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestListingSnapshots(t *testing.T) {
	t.Parallel()
	raw := listingFixture(t, "snapshots")
	token := strings.Repeat("x", 32)
	r := httptest.NewRequest("POST", "/v1/timeline", bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	Handler(missing{t}, nil, "fixed", token).ServeHTTP(w, r)
	var h timeline.History
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &h) != nil ||
		!slices.Equal(h.IDs, []string{"check-0", "check-40"}) {
		t.Fatal(w.Code, w.Body.String())
	}
	for i, round := range h.Rounds {
		if _, known := h.Elapsed(i); known || !round.Start.IsZero() || !round.End.IsZero() {
			t.Fatalf("snapshot became an event: %+v", round)
		}
	}
	runEvolution(t, string(raw), token, 400)
}

func TestListingChanges(t *testing.T) {
	t.Parallel()
	raw := listingFixture(t, "changes")
	token := strings.Repeat("x", 32)
	var in evolutionRequest
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	latest := runEvolution(t, string(raw), token, 200)
	var got task.Result
	if json.Unmarshal([]byte(latest), &got) != nil || got.Axis != "listing" ||
		got.Initial != "listed" || got.Final != "listed" || len(got.Applied) != 2 ||
		got.Applied[0].ID != "unlist" || got.Applied[0].To != "unlisted" ||
		got.Applied[1].ID != "relist" || got.Applied[1].From != "unlisted" {
		t.Fatal(latest)
	}
	send := func(status int) string {
		t.Helper()
		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		return runEvolution(t, string(body), token, status)
	}
	// The second transition occurred at 10:30 but only became visible at 10:45 UTC.
	*in.Cutoff = 1767264299999999
	before := send(200)
	var earlier task.Result
	if json.Unmarshal([]byte(before), &earlier) != nil || earlier.Final != "unlisted" ||
		len(earlier.Applied) != 1 || earlier.Applied[0].ID != "unlist" || strings.Contains(before, "relist") {
		t.Fatal(before)
	}
	slices.Reverse(in.Changes)
	if send(200) != before {
		t.Fatal("earlier view changed on redelivery")
	}
	*in.Cutoff = 1767264300000000
	if send(200) != latest {
		t.Fatal("delivery order changed the trajectory")
	}
	in.Changes = in.Changes[1:]
	broken := send(422)
	var problem task.Problem
	if json.Unmarshal([]byte(broken), &problem) != nil || problem.Code != "broken_chain" ||
		!slices.Equal(problem.IDs, []string{"relist"}) || strings.Contains(broken, "applied") {
		t.Fatal(broken)
	}
}
