package main

import (
	"os"
	"strings"
	"testing"
)

func TestBatch(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/lifecycle/batch-review.json")
	if err != nil {
		t.Fatal(err)
	}
	sample := string(raw)
	if err := verify(strings.NewReader(sample)); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{`"complete":true`, `"complete":false,"Complete":true`},
		{`"count":2`, `"count":3,"count":2`},
		{`"amount":"100.00"`, `"amount":"0","amou\u006et":"100.00"`},
		{`"snapshot_ref":"pg1"`, `"snapshot_ref":"  "`},
		{`"snapshot_ref":"pg1"`, `"snapshot_ref":" pg1"`},
		{`"count":2`, `"count":3`}, {"100.01", "200.01"}, {"es1", "es2"}, {"b1", "b2"}, {"log-2", "log-1"},
		{`"watermark_us":20`, `"watermark_us":19`}, {`"cursor":"c1"`, `"cursor":"c2"`}, {"true", "false"},
		{`"as_of_us":30`, `"as_of_us":31`}, {`"fact_id":"a","record_id":"log-2"`, `"fact_id":"b","record_id":"log-2"`},
	} {
		mutated := strings.Replace(sample, pair[0], pair[1], 1)
		if mutated == sample || verify(strings.NewReader(mutated)) == nil {
			t.Errorf("not rejected: %v", pair)
		}
	}
}
