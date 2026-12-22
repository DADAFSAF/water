package transport

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCountWindowAcrossMidnight(t *testing.T) {
	zone := time.FixedZone("Shanghai", 8*3600)
	midnight := time.Date(2026, 12, 2, 0, 0, 0, 0, zone)
	q := countWindow{Day: "today", Zone: "Asia/Shanghai"}
	before, err := q.resolve("P", midnight.Add(-time.Second))
	if err != nil {
		t.Fatal(err)
	}
	after, err := q.resolve("P", midnight)
	if err != nil {
		t.Fatal(err)
	}
	if before.EndUS != midnight.UnixMicro() || after.StartUS != before.EndUS ||
		before.QueriedAtUS != before.AsOfUS || after.AsOfUS <= before.AsOfUS {
		t.Fatal(before, after)
	}
	q.Day = "2026-12-01"
	fixed, err := q.resolve("P", midnight.Add(time.Hour))
	if err != nil || fixed.StartUS != before.StartUS || fixed.EndUS != before.EndUS || fixed.AsOfUS <= before.AsOfUS {
		t.Fatal(fixed, err)
	}
	q.Day = "yesterday"
	relative, err := q.resolve("P", midnight)
	if err != nil || relative.StartUS != fixed.StartUS || relative.EndUS != fixed.EndUS {
		t.Fatal(relative, err)
	}
	q.Start.value = &before.StartUS
	if _, err = q.resolve("P", midnight); err == nil {
		t.Fatal("accepted both relative day and absolute bounds")
	}
}

func TestObservationCutoffDefaultAndEpoch(t *testing.T) {
	started := time.UnixMicro(45)
	for _, tc := range []struct {
		body string
		want int64
	}{
		{`{"object_id":"X","start_us":-1,"end_us":10}`, 45},
		{`{"object_id":"X","start_us":-1,"end_us":10,"as_of_us":0}`, 0},
	} {
		var input observationPageRequest
		if err := json.Unmarshal([]byte(tc.body), &input); err != nil {
			t.Fatal(err)
		}
		if !input.resolve(readTarget{definition: declarationID}, started) || input.query().AsOfUS != tc.want {
			t.Fatalf("wrong visibility cutoff for %s, expected %d", tc.body, tc.want)
		}
	}
}
