package transport

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/task"
)

type blockedBody struct {
	reads   *atomic.Int32
	release <-chan struct{}
}

func (b blockedBody) Read([]byte) (int, error) {
	b.reads.Add(1)
	<-b.release
	return 0, io.EOF
}

func TestEvolutionAdmission(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		token := strings.Repeat("a", 32)
		h := RunRoutes(missing{t}, nil, []Client{{Name: "owner", Scope: "demo", Token: token, Evolution: true}}, yi.ApplyContext, nil, nil)
		post := func(ctx context.Context, data io.Reader, auth string) int {
			req := httptest.NewRequestWithContext(ctx, "POST", "/v1/tasks/evolution", data)
			req.Header.Set("Authorization", "Bearer "+auth)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			return w.Code
		}
		var reads atomic.Int32
		release := make(chan struct{})
		slow := blockedBody{&reads, release}
		done := make(chan int, 64)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		for range 63 {
			go func() { done <- post(t.Context(), slow, token) }()
		}
		synctest.Wait()
		canceled := make(chan struct{})
		go func() { defer close(canceled); post(ctx, slow, token) }()
		synctest.Wait()
		start := time.Now()
		if post(t.Context(), slow, "invalid") != http.StatusUnauthorized ||
			post(t.Context(), slow, token) != http.StatusTooManyRequests || !time.Now().Equal(start) {
			t.Error("full gate must authenticate first and reject overflow immediately")
		}
		cancel()
		synctest.Wait()
		select {
		case <-canceled:
		default:
			t.Error("canceled request still waiting")
		}
		if post(t.Context(), slow, token) != http.StatusTooManyRequests || time.Since(start) != 2*time.Second {
			t.Error("replacement did not acquire the freed waiting slot and time out")
		}
		synctest.Wait()
		if reads.Load() != 4 || len(done) != 59 {
			t.Errorf("reads=%d finished=%d", reads.Load(), len(done))
		}
		close(release)
		for range 59 {
			if <-done != http.StatusTooManyRequests {
				t.Error("waiting request not rejected")
			}
		}
		for range 4 {
			if <-done != http.StatusBadRequest {
				t.Error("expected invalid empty body")
			}
		}
		if code := post(t.Context(), bytes.NewReader(body), token); code != http.StatusOK {
			t.Errorf("valid request after release: %d", code)
		}
	})
}

func TestEvolutionClientIsolation(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
	if err != nil {
		t.Fatal(err)
	}
	clients := []Client{
		{Name: "slow", Scope: "demo", Token: strings.Repeat("a", 32), Evolution: true},
		{Name: "fast", Scope: "demo", Token: strings.Repeat("b", 32), Evolution: true},
		{Name: "reader", Scope: "demo", Token: strings.Repeat("c", 32), Queries: true},
	}
	synctest.Test(t, func(t *testing.T) {
		runs, err := task.NewRunner(task.Limits{Workers: 2, Clients: 2, Entries: 8, Pending: 4, PayloadBytes: 1 << 16, Retention: time.Minute}, RunAccess(nil, clients, nil), yi.ApplyContext)
		if err != nil {
			t.Fatal(err)
		}
		defer runs.Close()
		h := RunRoutes(missing{t}, nil, clients, yi.ApplyContext, nil, runs)
		post := func(client Client, data io.Reader, key string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(t.Context(), "POST", "/v1/tasks/evolution", data)
			req.Header.Set("Authorization", "Bearer "+client.Token)
			if key != "" {
				req.Header.Set("Prefer", "respond-async")
				req.Header.Set("Idempotency-Key", key)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			return w
		}
		var reads atomic.Int32
		release := make(chan struct{})
		slow := blockedBody{&reads, release}
		done := make(chan int, 32)
		for range 32 {
			go func() { done <- post(clients[0], slow, "").Code }()
		}
		synctest.Wait()
		start := time.Now()
		if reads.Load() != 2 || len(done) != 0 {
			t.Errorf("reads=%d finished=%d", reads.Load(), len(done))
		}
		if w := post(clients[0], bytes.NewReader(body), "key"); w.Code != 429 || !strings.Contains(w.Body.String(), "evolution intake busy") {
			t.Errorf("slow client overflow: %d", w.Code)
		}
		if w := post(clients[1], bytes.NewReader(body), ""); w.Code != 200 {
			t.Errorf("sync: %d", w.Code)
		}
		first := post(clients[1], bytes.NewReader(body), "key")
		retry := post(clients[1], bytes.NewReader(body), "key")
		if first.Code != 202 || retry.Code != 202 || first.Header().Get("Location") == "" || first.Header().Get("Location") != retry.Header().Get("Location") {
			t.Error("other client could not recover its receipt")
		}
		if !time.Now().Equal(start) || len(done) != 0 {
			t.Error("unrelated client waited for slow requests")
		}
		close(release)
		for range 32 {
			if <-done != 400 {
				t.Error("expected invalid empty body")
			}
		}
		if w := post(clients[0], bytes.NewReader(body), "key"); w.Code != 202 {
			t.Errorf("retry after release: %d", w.Code)
		}
	})
}

func TestEvolutionGlobalIntake(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var clients []Client
		for _, name := range []string{"a", "b", "c", "d", "e"} {
			clients = append(clients, Client{Name: name, Scope: "demo", Token: strings.Repeat(name, 32), Evolution: true})
		}
		h := RunRoutes(missing{t}, nil, clients, yi.ApplyContext, nil, nil)
		var reads atomic.Int32
		release := make(chan struct{})
		done := make(chan int, 5)
		for _, c := range clients {
			go func() {
				req := httptest.NewRequest("POST", "/v1/tasks/evolution", blockedBody{&reads, release})
				req.Header.Set("Authorization", "Bearer "+c.Token)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				done <- w.Code
			}()
		}
		synctest.Wait()
		if reads.Load() != 4 {
			t.Errorf("active=%d", reads.Load())
		}
		<-time.After(2 * time.Second)
		synctest.Wait()
		if len(done) != 1 {
			t.Errorf("expected one global wait timeout, got %d", len(done))
		}
		close(release)
		for i := range 5 {
			want := http.StatusBadRequest
			if i == 0 {
				want = http.StatusTooManyRequests
			}
			if status := <-done; status != want {
				t.Errorf("response %d: got %d, want %d", i, status, want)
			}
		}
	})
}
