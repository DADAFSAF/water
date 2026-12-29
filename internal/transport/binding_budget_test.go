package transport

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/catalog"
	"github.com/DADAFSAF/water/internal/source"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	pg "github.com/DADAFSAF/water/internal/source/postgres"
)

type bindingDeadlineProbe struct {
	elapsedDeclarationProbe
	datasetReads int
}

func (p *bindingDeadlineProbe) ReadHTTPBinding(ctx context.Context, _, _, dataset string) (catalog.PublishedHTTPBinding, error) {
	if dataset == "search" {
		return catalog.PublishedHTTPBinding{}, source.ErrObservationUnsupported
	}
	<-ctx.Done()
	if dataset == "late" {
		return catalog.PublishedHTTPBinding{}, source.ErrObservationUnsupported
	}
	return catalog.PublishedHTTPBinding{}, fmt.Errorf("http binding: %w", ctx.Err())
}

func (p *bindingDeadlineProbe) ReadDatasetBinding(ctx context.Context, _, _, dataset string) (catalog.PublishedDatasetBinding, error) {
	p.datasetReads++
	switch dataset {
	case "missing":
		return catalog.PublishedDatasetBinding{}, catalog.ErrBindingNotFound
	case "offline":
		return catalog.PublishedDatasetBinding{}, fmt.Errorf("catalog offline")
	case "timeout":
		return catalog.PublishedDatasetBinding{}, fmt.Errorf("driver timeout: %w", context.DeadlineExceeded)
	}
	<-ctx.Done()
	if dataset == "completed" {
		return catalog.PublishedDatasetBinding{}, nil
	}
	return catalog.PublishedDatasetBinding{}, fmt.Errorf("dataset binding: %w", ctx.Err())
}

func (p *bindingDeadlineProbe) ReadSourceBinding(ctx context.Context, project, pub, dataset string) (catalog.PublishedSourceBinding, error) {
	_, err := p.ReadDatasetBinding(ctx, project, pub, dataset)
	return catalog.PublishedSourceBinding{}, err
}

func TestQueryBindingDeadline(t *testing.T) {
	reg, err := httpobs.NewRegistry(`[{"scope":"P","service":"unused","contract":"v1","url":"http://127.0.0.1:1/events"}]`)
	if err != nil {
		t.Fatal(err)
	}
	const current = "definitions/" + declarationID
	const pub = "publications/" + declarationID
	const observation = `{"object_id":"x","start_us":0,"end_us":10,"as_of_us":11}`
	for _, tc := range []struct {
		path, body string
		reads      int
	}{
		{current + "/observations/events", observation, 1},
		{pub + "/observations/search", observation, 1},
		{pub + "/observations/late", observation, 1},
		{pub + "/snapshots/events", `{"object_id":"x"}`, 1},
		{pub + "/member-sums/events", `{"group_id":"g","membership_at_us":1,"sample_at_us":1,"as_of_us":2}`, 0},
		{current + "/counts/events", `{"start_us":0,"end_us":10}`, 1},
		{pub + "/counts/completed", `{"start_us":0,"end_us":10,"as_of_us":11}`, 1},
		{current + "/counts/events/details", `{"start_us":0,"end_us":10,"page":1,"page_size":10}`, 1},
		{current + "/counts/events/trend", `{"day":"today","time_zone":"UTC"}`, 1},
		{current + "/sql-results/events", `{"start_us":0,"end_us":10,"page":1,"page_size":10}`, 1},
	} {
		t.Run(tc.path, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				probe := new(bindingDeadlineProbe)
				d := Directory{Bindings: probe, ObservationSources: reg, CountSources: &pg.CountRegistry{}}
				out, duration := requestProjectRead(t, d, tc.path, tc.body)
				if out.Code != 504 || duration != budget.Query || probe.datasetReads != tc.reads || !strings.Contains(out.Body.String(), `"code":"gateway_timeout"`) {
					t.Errorf("status=%d duration=%s datasetReads=%d body=%s", out.Code, duration, probe.datasetReads, out.Body)
				}
			})
		})
	}
}

func TestQueryBindingFailureKinds(t *testing.T) {
	t.Parallel()
	for dataset, want := range map[string]int{"missing": 404, "offline": 503, "timeout": 504} {
		probe := new(bindingDeadlineProbe)
		d := Directory{Bindings: probe, CountSources: &pg.CountRegistry{}}
		out, _ := requestDefinitionRead(t, d, "/counts/"+dataset, `{"start_us":0,"end_us":10}`)
		if out.Code != want || probe.datasetReads != 1 {
			t.Errorf("%s: want status %d and one binding read, got %d and %d", dataset, want, out.Code, probe.datasetReads)
		}
	}
}
