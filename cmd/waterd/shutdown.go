package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Keep process termination separate from the normal read and task budgets.
// Returning to serveConfigured releases the task runner before its DB pools.
func serveHTTP(server *http.Server) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	return serveUntilStopped(ctx, server, listener, 5*time.Second)
}

func serveUntilStopped(ctx context.Context, server *http.Server, listener net.Listener, grace time.Duration) error {
	server.BaseContext = func(net.Listener) context.Context { return ctx }
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}

	// Serve closes its listener on shutdown. Use an independent deadline so
	// handlers can release resources even though their requests are cancelled.
	drain, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	err := server.Shutdown(drain)
	if errors.Is(err, context.DeadlineExceeded) {
		log.Print("HTTP shutdown deadline reached, closing remaining connections")
		err = server.Close()
	}
	if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
		return errors.Join(err, serveErr)
	}
	return err
}
