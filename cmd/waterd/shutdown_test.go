package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestServiceStop(t *testing.T) {
	for _, tc := range []struct {
		name  string
		grace time.Duration
		stall bool
	}{{"cancel_request", 3 * time.Second, false}, {"force_close", 100 * time.Millisecond, true}} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			active, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			defer close(release)
			s := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(active)
				<-r.Context().Done()
				close(cancelled)
				if tc.stall {
					<-release
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			})}
			done, response := make(chan error, 1), make(chan int, 1)
			go func() { done <- serveUntilStopped(ctx, s, listener, tc.grace) }()
			go func() {
				client := &http.Client{Timeout: 5 * time.Second}
				resp, err := client.Get("http://" + listener.Addr().String())
				if err != nil {
					response <- 0
					return
				}
				_ = resp.Body.Close()
				response <- resp.StatusCode
			}()
			select {
			case <-active:
			case <-time.After(3 * time.Second):
				t.Fatal("handler did not start")
			}
			stop()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("service did not stop")
			}
			select {
			case <-cancelled:
			default:
				t.Fatal("request did not receive shutdown")
			}
			if code := <-response; tc.stall && code != 0 || !tc.stall && code != http.StatusServiceUnavailable {
				t.Fatalf("unexpected client status on shutdown: %d", code)
			}
		})
	}
}

func TestServiceListenFailure(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := serveUntilStopped(t.Context(), &http.Server{}, listener, time.Second); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("unexpected listener failure: %v", err)
	}
}
