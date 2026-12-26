package main

import (
	"context"
	"sync"
)

const catalogConnections = 8

// pgx can still be waiting for a cancel acknowledgement after the HTTP
// deadline. Keep its slot until the driver returns, not just until we reply.
func boundedReadiness(limit int, query func(context.Context) error) (func(context.Context) error, func()) {
	slots := make(chan struct{}, limit)
	stopped := make(chan struct{})
	check := func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stopped:
			return context.Canceled
		case slots <- struct{}{}:
		}
		done := make(chan error, 1)
		go func() {
			defer func() { <-slots }()
			select {
			case <-stopped:
				done <- context.Canceled
				return
			default:
			}
			if err := ctx.Err(); err != nil {
				done <- err
				return
			}
			done <- query(ctx)
		}()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			if err == nil {
				return ctx.Err()
			}
			return err
		}
	}
	drain := sync.OnceFunc(func() {
		close(stopped)
		// Owning all slots means no probe can still use the catalog pool.
		for range limit {
			slots <- struct{}{}
		}
	})
	return check, drain
}
