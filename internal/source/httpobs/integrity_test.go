package httpobs

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/water/internal/source"
)

func TestRejectAmbiguousObservation(t *testing.T) {
	for _, body := range []string{
		`{"items":[{"retracted":null}]}`,
		`{"items":[{"RETRACTED":null}]}`,
		`{"coverage":{"complete":false,"Complete":true}}`,
		`{"items":[{"revision":1,"revisio\u006e":2}]}`,
		`{"items":[{"occurred_at_us":1,"occurred_at_us":2}]}`,
	} {
		if decodeObservation(strings.NewReader(body), &Page{}) == nil {
			t.Errorf("accepted %s", body)
		}
	}
	var p Page
	if err := decodeObservation(strings.NewReader(`{"items":[{"revision":1},{"revision":1}]}`), &p); err != nil || len(p.Items) != 2 {
		t.Fatalf("repeated rows changed: %v", err)
	}
}

func TestObservationNullSemantics(t *testing.T) {
	for _, raw := range []string{
		`{"links":[{"Until":null}]}`, `{"events":[{"sequence":null}]}`,
		`{"coverage":{"complete":true,"missing_partitions":null}}`,
		`{"coverage":{"complete":false,"reason":"partial","missing_partitions":[null]}}`,
		`{"coverage":{"watermark_us":null}}`, `{"snapshot_as_of_us":null}`, `{"observed_max_available_us":null}`,
		`{"rows":[{"total_for":null,"entity_id":"A"}]}`,
		`{"member_keys":null}`, `{"group_keys":null}`,
		`{"facts":[{"value":{"Unit":null}}]}`,
		`{"rows":[{"values":{"elapsed":{"unit":null}}}]}`,
		`{"request":{"object_key":null}}`, `{"rows":[{"values":{"amount":{"Null":null}}}]}`, `{"events":[{"Snapshot":null}]}`, `{"periods":{"prior":{"complete":null}}}`, `{"periods":{"current":{"covered_until_us":null}}}`, `{"next_cursor":null}`} {
		if err := checkObservationFields([]byte(raw), nil); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	const valid = `{"events":[{"sequence":0}],"links":[{}],"snapshot_as_of_us":0,"observed_max_available_us":0,"coverage":{"complete":true,"missing_partitions":[]},"rows":[{"times_us":{"retracted":null,"snapshot":0},"retracted":false}],"periods":{"prior":{"unit":null}}}`
	if err := checkObservationFields([]byte(valid), nil); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownWithdrawalRecovery(t *testing.T) {
	const prefix = `{"object_id":"x","existence":"present","coverage":{"complete":true},"items":[{"object_id":"x","record_id":"a","revision":1,"occurred_at_us":0,"available_at_us":0,"retracted":`
	values := make(chan string, 2)
	values <- "null"
	values <- "false"
	close(values)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(prefix + <-values + "}]}"))
	}))
	defer srv.Close()
	q := Query{ObjectID: "x", EndUS: 1, AsOfUS: 1, Limit: 1}
	reader := readerFor(t, srv.URL+"/read", true)
	first, err := reader.Read(t.Context(), q)
	var drift *source.FieldDrift
	if !errors.As(err, &drift) || drift.Field != "retracted" || drift.Actual != "null" || len(first.Items) != 0 {
		t.Fatalf("invalid source accepted: %+v %v", first, err)
	}
	again, err := reader.Read(t.Context(), q)
	if err != nil || len(again.Items) != 1 || again.Items[0].Retracted || *again.Items[0].Occurred != 0 {
		t.Fatalf("retry: %+v %v", again, err)
	}
}
