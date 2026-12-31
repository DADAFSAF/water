package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// The gateway and Water share a private, operator-owned runtime directory.
// A public TCP listener must never accept project assertions.
func privateListener(path string) (net.Listener, error) {
	parent := filepath.Dir(path)
	info, err := os.Lstat(parent)
	if runtime.GOOS != "linux" || !filepath.IsAbs(path) || filepath.Clean(path) != path || err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, errors.New("gateway socket requires a private Linux directory (0700)")
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil || resolved != parent {
		return nil, errors.New("invalid gateway socket directory")
	}
	return net.Listen("unix", path)
}

func probesOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.EscapedPath() != "/readyz" {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func serveGateway(server *http.Server, path string, gateway http.Handler) error {
	socket, err := privateListener(path)
	if err != nil {
		return err
	}
	tcp, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return errors.Join(err, socket.Close())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	probe := &http.Server{Handler: probesOnly(server.Handler), ReadHeaderTimeout: server.ReadHeaderTimeout, ReadTimeout: server.ReadTimeout, WriteTimeout: server.WriteTimeout, IdleTimeout: server.IdleTimeout}
	server.Handler = gateway
	done := make(chan error, 2)
	go func() { done <- serveUntilStopped(ctx, probe, tcp, 5*time.Second) }()
	go func() { done <- serveUntilStopped(ctx, server, socket, 5*time.Second) }()
	first := <-done
	stop()
	return errors.Join(first, <-done)
}
