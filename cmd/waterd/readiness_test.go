package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestReadinessDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		check, drain := boundedReadiness(2, func(ctx context.Context) error {
			calls.Add(1)
			<-ctx.Done()
			<-release
			return nil
		})
		// All three callers must finish on time, with only two driver calls.
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		results := make(chan error, 3)
		for range cap(results) {
			go func() { results <- check(ctx) }()
		}
		for range cap(results) {
			if err := <-results; !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expired probe: %v", err)
			}
		}
		drained := make(chan struct{})
		go func() { drain(); close(drained) }()
		synctest.Wait()
		select {
		case <-drained:
			t.Error("shutdown did not wait for database cleanup")
		default:
		}
		if err := check(t.Context()); !errors.Is(err, context.Canceled) {
			t.Errorf("accepted probe during shutdown: %v", err)
		}
		close(release)
		<-drained
		drain()
		if calls.Load() != 2 {
			t.Errorf("driver calls: %d", calls.Load())
		}
	})
}
