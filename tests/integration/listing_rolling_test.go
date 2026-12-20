//go:build integration && rolling

package integration

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
)

// TestListingRolling uses a real retention interval in a dedicated waterd.
func TestListingRolling(t *testing.T) {
	withRollingClients(t, rollClients)
}

// TestListingRollingBurst repeats paired bursts while the original tasks expire.
func TestListingRollingBurst(t *testing.T) {
	withRollingClients(t, rollBursts)
}

func withRollingClients(t *testing.T, run func(*testing.T, [2]*rollingClient)) {
	t.Helper()
	withCatalog(t, func(t *testing.T, pool *sql.DB, store postgres.Store) {
		withListingSource(t, store, func(f listingSource, t *testing.T, store postgres.Store) {
			binary := f.buildWaterd(t, store)
			binary.secondToken = rand.Text() + rand.Text()
			publication := publishListing(t, store, "listing", "", 1)
			binary.withServer(t, publication, func(reader listingServer) {
				peer := reader
				peer.token = binary.secondToken
				inline, err := os.ReadFile("../../testdata/lifecycle/evolution.json")
				if err != nil {
					t.Fatal(err)
				}
				before := taskTableCounts(t, pool)
				run(t, [2]*rollingClient{
					{server: reader, body: listingBody(t, publication, 45), final: "listed", steps: [2]string{"unlist", "relist"}},
					{server: peer, body: inline, final: "A", steps: [2]string{"enter", "return"}},
				})
				if taskTableCounts(t, pool) != before {
					t.Fatal("rolling submissions changed catalog row counts")
				}
			})
		})
	})
}

type rollingClient struct {
	server listingServer
	body   []byte
	final  string
	steps  [2]string
	want   *task.Result
	ids    [64]string
	next   int
}

func (c *rollingClient) submit(t *testing.T) submission {
	t.Helper()
	got := c.server.send(t.Context(), c.body, fmt.Sprintf("rolling-%d", c.next))
	if got.err != nil {
		t.Fatal(got.err)
	}
	return got
}

func (c *rollingClient) full(t *testing.T) {
	t.Helper()
	if got := c.submit(t); got.status != http.StatusTooManyRequests || got.reason != "run capacity reached" || got.id != "" {
		t.Fatalf("%s unexpectedly admitted key %d: %d", c.final, c.next, got.status)
	}
}

func (c *rollingClient) verify(t *testing.T, id string) {
	t.Helper()
	result := c.server.waitRun(t, id, task.Succeeded).Result
	if result == nil || result.Final != c.final || len(result.Applied) != 2 ||
		result.Applied[0].ID != c.steps[0] || result.Applied[1].ID != c.steps[1] ||
		result.Provenance == nil || result.Provenance.ResultDigest == "" {
		t.Fatalf("incorrect %s history", c.final)
	}
	if c.want == nil {
		c.want = result
	} else if !reflect.DeepEqual(c.want, result) {
		t.Fatalf("%s result or provenance changed", c.final)
	}
}

// A retry always uses the same key until it receives a new receipt.
func (c *rollingClient) fill(t *testing.T, other *rollingClient, seen map[string]bool, deadline time.Time) {
	t.Helper()
	for range 32 {
		got := c.submit(t)
		for got.status == http.StatusTooManyRequests && c.next >= 64 && time.Now().Before(deadline) {
			other.full(t)
			<-time.After(3 * time.Second)
			got = c.submit(t)
		}
		if got.status != http.StatusAccepted || got.id == "" || seen[got.id] {
			t.Fatalf("%s key %d: expected unique receipt, status %d", c.final, c.next, got.status)
		}
		seen[got.id] = true
		c.verify(t, got.id)
		slot := c.next % len(c.ids)
		if old := c.ids[slot]; old != "" {
			c.server.readRun(t, old, false, http.StatusNotFound)
		}
		c.ids[slot] = got.id
		c.next++
	}
	other.server.readRun(t, c.ids[(c.next-1)%len(c.ids)], false, http.StatusNotFound)
}

func seedClients(t *testing.T, clients [2]*rollingClient) (time.Time, map[string]bool) {
	t.Helper()
	start := time.Now()
	seen := make(map[string]bool)
	for batch := range 4 {
		c, other := clients[batch%2], clients[1-batch%2]
		c.fill(t, other, seen, time.Time{})
		if c.next == 64 {
			c.full(t)
		}
		t.Logf("original batch %d completed at %v", batch+1, time.Since(start))
		if batch < 3 {
			// Deliberately stagger expiry times, independent of request completion checks.
			<-time.After(25 * time.Second)
		}
	}
	return start, seen
}

func rollClients(t *testing.T, clients [2]*rollingClient) {
	t.Helper()
	start, seen := seedClients(t, clients)
	for batch := range 4 {
		c, other := clients[batch%2], clients[1-batch%2]
		c.fill(t, other, seen, start.Add(9*time.Minute))
		for _, client := range clients {
			client.full(t)
			for _, id := range client.ids {
				client.verify(t, id)
			}
		}
		t.Logf("replacement batch %d at %v: 32 expired, 128 retained results verified, both quotas full", batch+1, time.Since(start))
	}
}

type rollingStats struct {
	receipts          map[string]string
	retries, rejected int
}

// Slots track the original completion order, independent of the order in
// which HTTP responses arrive. Only a new receipt can replace an old slot.
func (s *rollingStats) record(t *testing.T, c *rollingClient, batch []submission, seen map[string]bool) {
	t.Helper()
	for _, r := range batch {
		prior := s.receipts[r.key]
		switch {
		case r.status == 429 && r.reason == "run capacity reached" && r.id == "" && prior == "":
			s.rejected++
		case r.status != 202 || r.id == "":
			t.Fatalf("%s %s unexpected status %d, reason %q", c.final, r.key, r.status, r.reason)
		case prior != "":
			if r.id != prior {
				t.Fatal("a live key changed receipts")
			}
			s.retries++
		default:
			if seen[r.id] {
				t.Fatal("duplicate ID for distinct client/key pairs")
			}
			seen[r.id] = true
			s.receipts[r.key] = r.id
			c.verify(t, r.id)
			slot := c.next % len(c.ids)
			c.server.readRun(t, c.ids[slot], false, http.StatusNotFound)
			c.ids[slot] = r.id
			c.next++
		}
	}
}

func checkRollingCheckpoint(t *testing.T, clients [2]*rollingClient, stage int) {
	t.Helper()
	for i, c := range clients {
		want := 64 + 32*((stage+1-i)/2)
		if c.next != want {
			t.Fatalf("stage %d client %d: got %d tasks, want %d", stage, i, c.next, want)
		}
		c.full(t)
		for _, id := range c.ids {
			c.verify(t, id)
		}
		clients[1-i].server.readRun(t, c.ids[(c.next-1)%64], false, http.StatusNotFound)
	}
}

// Keep one burst's connections available across retries and count actual
// connections acquired by POSTs, excluding status polling.
type burstTransport struct {
	*http.Transport
	fresh, reused atomic.Int64
}

func (b *burstTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost {
		return b.Transport.RoundTrip(req)
	}
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		if info.Reused {
			b.reused.Add(1)
		} else {
			b.fresh.Add(1)
		}
	}}
	return b.Transport.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
}

func rollBursts(t *testing.T, clients [2]*rollingClient) {
	t.Helper()
	pool := &burstTransport{Transport: &http.Transport{MaxIdleConnsPerHost: 64, IdleConnTimeout: 30 * time.Second}}
	defer pool.CloseIdleConnections()
	defer func() { t.Logf("POST connections: %d fresh, %d reused", pool.fresh.Load(), pool.reused.Load()) }()
	for _, c := range clients {
		base := c.server.client
		c.server.client = &http.Client{Transport: pool, Timeout: base.Timeout, CheckRedirect: base.CheckRedirect}
	}
	start, seen := seedClients(t, clients)
	sources := []loadClient{{clients[0].server, clients[0].body}, {clients[1].server, clients[1].body}}
	stats := [2]rollingStats{{receipts: make(map[string]string)}, {receipts: make(map[string]string)}}
	rounds := 0
	for wave := range 2 {
		keys := make([]string, 32)
		for i := range keys {
			keys[i] = fmt.Sprintf("renew-%d", wave*32+i)
		}
		stage := wave * 2
		for {
			if time.Since(start) > 9*time.Minute {
				t.Fatal("rolling burst deadline exceeded")
			}
			batches := submitTogether(t, keys, sources...)
			rounds++
			for i, c := range clients {
				stats[i].record(t, c, batches[i], seen)
			}
			if stage == wave*2 && clients[0].next == 96+wave*32 {
				stage++
				checkRollingCheckpoint(t, clients, stage)
				t.Logf("stage %d at %v: database recovered, peer still full, 128 live results verified", stage, time.Since(start))
			}
			if clients[1].next == 96+wave*32 {
				if stage != wave*2+1 {
					t.Fatal("inline client recovered before database checkpoint")
				}
				checkRollingCheckpoint(t, clients, stage+1)
				t.Logf("stage %d at %v: inline recovered, 128 live results verified", stage+1, time.Since(start))
				break
			}
			<-time.After(3 * time.Second)
		}
		// At capacity, replay all 64 client/key pairs before changing keys.
		for i, batch := range submitTogether(t, keys, sources...) {
			stats[i].record(t, clients[i], batch, seen)
		}
		rounds++
	}
	for i, s := range stats {
		if len(s.receipts) != 64 || s.retries < 64 || s.rejected == 0 || len(s.receipts)+s.retries+s.rejected != rounds*32 {
			t.Fatalf("client %d incomplete burst accounting", i)
		}
		t.Logf("client %d: %d rounds, %d new, %d same-key receipts, %d capacity rejections", i, rounds, len(s.receipts), s.retries, s.rejected)
	}
}
