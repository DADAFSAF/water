package infra

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRegistrationIdentity(t *testing.T) {
	for _, raw := range []string{
		`{"project_id":"other","project_id":"P"}`,
		`{"project_id":"other","PROJECT_ID":"P"}`,
		`{"project_id":null,"project_id":"P"}`,
		`{"project_id":"other","project_i\u0064":"P"}`,
		`{"project_id":"P","project_id":"P"}`,
	} {
		if exists, err := checkProject(strings.NewReader(raw), "P"); exists || err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestRegistrationInterruptedThenRecovered(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/infra/api/project-registrations/P" {
			http.NotFound(w, r)
			return
		}
		select {
		case <-started:
			_, _ = io.WriteString(w, `{"project_id":"P","enabled":false,"metadata":{"project_id":"Q"}}`)
		default:
			close(started)
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	projects, err := NewProjects(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := projects.Exists(ctx, "P"); done <- err }()
	select {
	case <-started:
		cancel()
	case <-time.After(3 * time.Second):
		t.Fatal("no registration request")
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if _, err := projects.Exists(expired, "P"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if ok, err := projects.Exists(t.Context(), "P"); err != nil || !ok {
		t.Fatalf("recovery: %v %v", ok, err)
	}
}
