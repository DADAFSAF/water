package elasticsearch

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
)

func TestLookaheadMustMatchQuery(t *testing.T) {
	r := Reader{dedicated: true, fields: fields{Object: "obj", Record: "id", Occurred: "at", Available: "visible", Revision: "rev"}}
	q := source.Query{ObjectID: "X", StartUS: 0, EndUS: 10, AsOfUS: 5, Limit: 1}
	const row = `{"fields":{"obj":["X"],"id":["b"],"at":[1],"visible":[2],"rev":[1]},"sort":[1,"b"]}`
	first := strings.ReplaceAll(row, `"b"`, `"a"`)
	for name, extra := range map[string]string{
		"valid":        row,
		"other":        strings.Replace(row, `"X"`, `"Y"`, 1),
		"future":       strings.Replace(row, "[2]", "[6]", 1),
		"outside":      strings.ReplaceAll(row, "[1", "[10"),
		"bad revision": strings.Replace(row, `"rev":[1]`, `"rev":[0]`, 1),
	} {
		resp, err := decodeSearch(strings.NewReader(`{"timed_out":false,"_shards":{"failed":0},"hits":{"hits":[` + first + "," + extra + "]}}"))
		if err != nil {
			t.Fatal(err)
		}
		p, err := r.page(resp, q, nil)
		if name == "valid" {
			if err != nil || p.Next == "" || len(p.Items) != 1 {
				t.Fatal(p, err)
			}
		} else if err == nil || p.Next != "" {
			t.Errorf("accepted %s lookahead", name)
		}
	}
}

func TestCursorRequiresRegisteredResourceAndClock(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); writeLogs(t, w, "P", []string{"a", "b"}) }))
	defer server.Close()
	entry := fmt.Sprintf(`{"scope":"P","source_ref":"es","resource_ref":"logs","version":"1","url":%q,"live_paging":true,"index":"logs","project_field":"service.name"}`, server.URL)
	reg, err := NewRegistry("[" + entry + "," + strings.Replace(entry, `"1"`, `"2"`, 1) + "]")
	if err != nil {
		t.Fatal(err)
	}
	b := mappedLogs("service.name")
	r, err := reg.Resolve("P", b)
	if err != nil {
		t.Fatal(err)
	}
	q := source.Query{ObjectID: "same", StartUS: 0, EndUS: 10, AsOfUS: 5, Limit: 1}
	reader := r.(Reader)
	token := func(clock string) string {
		raw := fmt.Sprintf(`{"Scope":%q,"Key":{%s"ID":"a"}}`, reader.scope(q), clock)
		return base64.RawURLEncoding.EncodeToString([]byte(raw))
	}
	for _, clock := range []string{"", `"Time":null,`, `"Time":5,"time":0,`} {
		q.Cursor = token(clock)
		if _, err = r.Read(t.Context(), q); !errors.Is(err, source.ErrInvalidCursor) {
			t.Errorf("accepted missing or ambiguous clock: %v", err)
		}
	}
	q.Cursor = token(`"Time":0,`)
	if _, err = reader.cursor(q); err != nil {
		t.Fatal(err)
	}
	q.Cursor = ""
	first, err := r.Read(t.Context(), q)
	if err != nil || first.Next == "" || calls.Load() != 1 {
		t.Fatal(first, err, calls.Load())
	}
	q.Cursor = first.Next
	b.Version = "2"
	next, err := reg.Resolve("P", b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = next.Read(t.Context(), q); !errors.Is(err, source.ErrInvalidCursor) || calls.Load() != 1 {
		t.Errorf("changed resource requested ES: %d, %v", calls.Load(), err)
	}
}

func TestNullSortTimeDoesNotMeanEpoch(t *testing.T) {
	var h hit
	if err := json.Unmarshal([]byte(`{"fields":{"obj":["X"],"id":["b"],"at":[0],"visible":[2],"rev":[1]},"sort":[null,"b"]}`), &h); err != nil {
		t.Fatal(err)
	}
	r := Reader{dedicated: true, fields: fields{Object: "obj", Record: "id", Occurred: "at", Available: "visible", Revision: "rev"}}
	if _, _, err := r.record(h); err == nil {
		t.Fatal("null sort time accepted")
	}
}

func TestPrematureSearchDoesNotReturnAnEmptyPage(t *testing.T) {
	q := source.Query{ObjectID: "X", StartUS: 0, EndUS: 10, AsOfUS: 5, Limit: 1}
	for _, early := range []string{"true", "false"} {
		resp, err := decodeSearch(strings.NewReader(`{"timed_out":false,"terminated_early":` + early + `,"_shards":{"failed":0},"hits":{"hits":[]}}`))
		if err != nil {
			t.Fatal(err)
		}
		page, err := (Reader{}).page(resp, q, nil)
		if (err != nil) != (early == "true") || page.Next != "" {
			t.Errorf("terminated_early=%s error=%v", early, err)
		}
	}
}
