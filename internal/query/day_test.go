package query

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/semantic"
)

type dailyStub struct {
	reads, resolutions int
	active             string
	plans              []DayPlan
}

func (s *dailyStub) Active(_ context.Context, project, measure string, _ time.Time) (Publication, error) {
	s.resolutions++
	if project != "shop" || measure != "requests" {
		return Publication{}, errors.New("wrong lookup scope")
	}
	return Publication{ID: s.active, Roles: semantic.TimeRoles{Allowed: []string{"occurred"}, Default: "occurred"}}, nil
}

func (s *dailyStub) ReadDay(_ context.Context, p DayPlan) (DailyData, error) {
	s.reads++
	s.plans = append(s.plans, p)
	n := int64(100)
	if s.reads > 1 {
		n = 105
	}
	watermark := p.AsOfUS - 1000000
	return DailyData{Count: &n, DetailRefs: []string{"repeat", "repeat"}, WatermarkUS: &watermark}, nil
}

func TestRefreshPinsEachDailyRead(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	started := time.Date(2026, 12, 2, 1, 0, 0, 0, zone)
	s := &dailyStub{active: "v1"}
	q := DayRequest{Project: "shop", Measure: "requests", Zone: zone, Started: started}
	first, err := ReadDay(t.Context(), q, s)
	if err != nil || first.Plan.Publication != "v1" || first.Plan.AsOfUS != started.UnixMicro() || *first.Data.Count != 100 {
		t.Fatal(first, err)
	}
	q.Started = q.Started.Add(time.Hour)
	s.active = "v2"
	later, err := ReadDay(t.Context(), q, s)
	if err != nil || later.Plan.Publication != "v2" || later.Plan.Window != first.Plan.Window || *later.Data.Count != 105 {
		t.Fatal(later, err)
	}
	if later.Data.Complete || later.Data.WatermarkUS == nil || !reflect.DeepEqual(later.Data.DetailRefs, []string{"repeat", "repeat"}) {
		t.Fatal(later)
	}
	start, end, bounded := later.Plan.Window.Bounds()
	if !bounded || start != time.Date(2026, 12, 1, 0, 0, 0, 0, zone).UnixMicro() || end != time.Date(2026, 12, 2, 0, 0, 0, 0, zone).UnixMicro() {
		t.Fatal(start, end)
	}
	if s.reads != 2 || s.resolutions != 2 || first.Data.Count == later.Data.Count {
		t.Fatal("expected one resolution and a fresh read per query")
	}
}

func TestDailyCutoffAndRoleRejection(t *testing.T) {
	s := &dailyStub{active: "v1"}
	zero := int64(0)
	req := DayRequest{Project: "shop", Measure: "requests", Day: "1970-01-01", Zone: time.UTC, Started: time.Unix(10, 0), AsOfUS: &zero, Role: "received"}
	if _, err := ReadDay(t.Context(), req, s); err == nil || s.reads != 0 {
		t.Fatal("queried with an undeclared role")
	}
	req.Role = ""
	got, err := ReadDay(t.Context(), req, s)
	if err != nil || got.Plan.AsOfUS != 0 || s.reads != 1 {
		t.Fatal(got, err)
	}
}
