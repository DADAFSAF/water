package transport

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/workflow"
)

func TestCombinedReadDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start, end := int64(1), int64(20)
		input := analysisInput{Request: workflow.Request{Start: &start, End: &end, Cutoff: &end}}
		var calls atomic.Int32
		lateDone := make(chan struct{})
		for _, scenario := range []string{"deadline", "cancelled", "retry"} {
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
			req := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
			reads := Directory{}.newAnalysisReads(req, input)
			fast := stateRef{Dataset: "counts", ID: "counts-1", Digest: "abc", Status: "ok"}
			slow := stateRef{Dataset: "logs", ID: "logs-1", Digest: "xyz", Status: "ok"}
			reads.steps["aggregate"] = analysisRead{binding: fast, read: func() analysisPart {
				calls.Add(1)
				return analysisPart{stateRef: fast, Count: &start}
			}}
			reads.steps["evidence"] = analysisRead{binding: slow, read: func() analysisPart {
				calls.Add(1)
				if scenario == "deadline" {
					// The driver cleans up slowly and eventually returns a stale success.
					time.Sleep(70 * time.Second)
					close(lateDone)
				}
				return analysisPart{stateRef: slow}
			}}
			if scenario == "cancelled" {
				cancel()
			}
			w := httptest.NewRecorder()
			then := time.Now()
			reads.run(w, req)
			cancel()
			var got struct {
				Partial             bool
				Aggregate, Evidence analysisPart
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if scenario == "cancelled" {
				if calls.Load() != 2 || !got.Partial || got.Evidence.Status != "unavailable" || got.Aggregate.Count != nil {
					t.Errorf("cancelled request performed reads: %s", w.Body)
				}
				continue
			}
			if got.Aggregate.Count == nil || *got.Aggregate.Count != 1 || got.Aggregate.Status != "ok" {
				t.Fatal("lost completed count")
			}
			if scenario == "deadline" {
				want := slow
				want.Status = "timeout"
				if time.Since(then) != 50*time.Second || !got.Partial || got.Evidence.stateRef != want {
					t.Errorf("late result at %s: %s", time.Since(then), w.Body)
				}
			} else if calls.Load() != 4 || got.Partial || got.Evidence.stateRef != slow {
				t.Errorf("retry: %s", w.Body)
			}
		}
		<-lateDone
		synctest.Wait()
		if calls.Load() != 4 {
			t.Fatalf("unexpected read count %d", calls.Load())
		}
	})
}
