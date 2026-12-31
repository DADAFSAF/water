package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestProbeBoundary(t *testing.T) {
	handler := probesOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	for path, want := range map[string]int{"/readyz": 200, "/v1/queries": 404, "/v1/projects/A/modules": 404} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-Water-Project", "A")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(path, w.Code)
		}
	}
}

func TestPrivateListener(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux gateway")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.sock")
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if l, err := privateListener(path); err == nil {
		if closeErr := l.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("public directory accepted")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		l, err := privateListener(path)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- serveUntilStopped(ctx, &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}, l, time.Second)
		}()
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", path)
		}}
		c := http.Client{Transport: tr, Timeout: time.Second}
		res, err := c.Get("http://water/check")
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if err := res.Body.Close(); err != nil {
			t.Error(err)
		}
		tr.CloseIdleConnections()
		if err := <-done; err != nil || res.StatusCode != 204 {
			t.Fatal(err, res.Status)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("socket not released")
		}
	}
}
