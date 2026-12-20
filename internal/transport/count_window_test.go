package transport

import (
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
	q.Start = &before.StartUS
	if _, err = q.resolve("P", midnight); err == nil {
		t.Fatal("accepted both relative day and absolute bounds")
	}
}
