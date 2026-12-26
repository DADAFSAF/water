package metric_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/core/metric"
	"github.com/DADAFSAF/water/internal/core/model"
	"github.com/DADAFSAF/water/internal/core/semantic"
	"github.com/DADAFSAF/water/internal/core/temporal"
)

func requestTime(h, m, s int) int64 {
	return time.Date(2026, 12, 1, h, m, s, 0, time.FixedZone("UTC+8", 8*3600)).UnixMicro()
}

func TestLateRequestTimeRoles(t *testing.T) {
	from, split, to := requestTime(9, 0, 0), requestTime(10, 0, 0), requestTime(11, 0, 0)
	morning, err := temporal.NewWindowUS(from, &split)
	if err != nil {
		t.Fatal(err)
	}
	after, err := temporal.NewWindowUS(split, &to)
	if err != nil {
		t.Fatal(err)
	}
	visible := requestTime(10, 5, 0)
	started, completed := requestTime(9, 59, 59), requestTime(10, 0, 2)
	rows := []metric.TimedSample{{AvailableUS: &visible, TimesUS: map[string]*int64{"started": &started, "completed": &completed},
		Thing: model.Thing{Ref: model.ObjectRef{Namespace: "demo", TypeCode: "endpoint", Key: []model.KeyPart{{Name: "id", Value: "101"}}}}}}
	roles := semantic.TimeRoles{Default: "started", Allowed: []string{"started", "completed"}}
	for _, tc := range []struct {
		name, role, wantRole string
		window               temporal.WindowUS
		cutoff               int64
		want, late           int
	}{
		{"not yet visible", "", "started", morning, requestTime(10, 3, 0), 0, 1},
		{"default", "", "started", morning, visible, 1, 0},
		{"completed morning", "completed", "completed", morning, visible, 0, 0},
		{"completed later", "completed", "completed", after, visible, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := metric.SelectTime(roles, tc.role, tc.window, tc.cutoff, rows)
			if err != nil || got.Role != tc.wantRole || len(got.Positions) != tc.want || got.NotYetVisible != tc.late {
				t.Fatalf("%+v %v", got, err)
			}
			for _, i := range got.Positions {
				if rows[i].Thing.Ref.Key[0].Value != "101" {
					t.Fatal("changed the source identity")
				}
			}
		})
	}
	rows[0].TimesUS["started"] = &split
	checkBoundary(t, roles, rows, morning, after, visible)
}

func checkBoundary(t *testing.T, roles semantic.TimeRoles, rows []metric.TimedSample, first, second temporal.WindowUS, cutoff int64) {
	t.Helper()
	left, err := metric.SelectTime(roles, "", first, cutoff, rows)
	if err != nil || len(left.Positions) != 0 {
		t.Fatal(left, err)
	}
	right, err := metric.SelectTime(roles, "", second, cutoff, rows)
	if err != nil || !slices.Equal(right.Positions, []int{0}) {
		t.Fatal(right, err)
	}
	roles.Default = ""
	got, err := metric.SelectTime(roles, "", second, cutoff, rows)
	var needed *semantic.RoleRequired
	if !errors.As(err, &needed) || !slices.Equal(needed.Choices, roles.Allowed) || len(got.Positions) != 0 {
		t.Fatal(got, err)
	}
	needed.Choices[0] = "other"
	if roles.Allowed[0] != "started" {
		t.Fatal("choices alias declaration")
	}
}

func TestEpochAndMissingTime(t *testing.T) {
	end := int64(1)
	window, err := temporal.NewWindowUS(0, &end)
	if err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	rows := []metric.TimedSample{
		{AvailableUS: &zero, TimesUS: map[string]*int64{"started": &zero}},
		{AvailableUS: &zero},
		{},
	}
	roles := semantic.TimeRoles{Allowed: []string{"started"}}
	got, err := metric.SelectTime(roles, "", window, 0, rows)
	if err != nil || got.MissingAvailability != 1 || got.MissingRoleTime != 1 || !slices.Equal(got.Positions, []int{0}) {
		t.Fatal(got, err)
	}
	if _, err := metric.SelectTime(roles, "completed", window, 0, rows); err == nil {
		t.Fatal("accepted undeclared request role")
	}
	roles.Default = "completed"
	if _, err := metric.SelectTime(roles, "started", window, 0, rows); err == nil {
		t.Fatal("accepted invalid default declaration")
	}
}
