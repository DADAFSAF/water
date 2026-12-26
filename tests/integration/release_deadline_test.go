//go:build integration

package integration

import (
	"database/sql"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/jackc/pgx/v5/pgproto3"
)

// TestReadinessDeadline exercises the shipped driver, not just a handler.
// Accept a query and the driver's cancel packet but never acknowledge either.
func TestReadinessDeadline(t *testing.T) {
	withCatalog(t, func(t *testing.T, _ *sql.DB, store postgres.Store) {
		binary := buildCatalogWaterd(t, store)
		pg := newProbePG(t)
		binary.catalogDSN = fmt.Sprintf("host=127.0.0.1 port=%d user=probe dbname=water_test sslmode=disable default_query_exec_mode=simple_protocol", pg.listener.Addr().(*net.TCPAddr).Port)
		binary.withServer(t, "", func(s listingServer) {
			pg.stall.Store(true)
			start := time.Now()
			checkReadiness(t, s, 503)
			elapsed := time.Since(start)
			if elapsed < 1500*time.Millisecond || elapsed > 3*time.Second {
				t.Fatalf("probe took %v with an unresponsive database, want a two-second response budget", elapsed)
			}
			t.Logf("unresponsive PG probe latency: %v", elapsed)
			select {
			case <-pg.cancelled:
			case <-time.After(time.Second):
				t.Fatal("no database cancel request")
			}
			checkReadiness(t, s, 200)
			// pgx may issue a second cancel during asyncClose, with its own
			// 15s deadline. Require real peer EOF before the fixture times out.
			select {
			case err := <-pg.released:
				if err != nil {
					t.Fatalf("expected driver to close the stalled connection: %v", err)
				}
				t.Logf("stalled connection released after %v", time.Since(start))
			case <-time.After(22 * time.Second):
				t.Fatal("stalled database connection was not released")
			}
			checkReadiness(t, s, 200)
		})
	})
}

type probePG struct {
	listener  net.Listener
	stall     atomic.Bool
	cancelled chan struct{}
	released  chan error
	workers   sync.WaitGroup
}

func newProbePG(t *testing.T) *probePG {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pg := &probePG{listener: ln, cancelled: make(chan struct{}, 1), released: make(chan error, 1)}
	pg.workers.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			pg.workers.Go(func() { pg.respond(conn) })
		}
	})
	t.Cleanup(func() {
		_ = ln.Close()
		pg.workers.Wait()
	})
	return pg
}

func (pg *probePG) respond(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return
	}
	backend := pgproto3.NewBackend(conn, conn)
	first, err := backend.ReceiveStartupMessage()
	if err != nil {
		return
	}
	if _, ok := first.(*pgproto3.CancelRequest); ok {
		select {
		case pg.cancelled <- struct{}{}:
		default:
		}
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.BackendKeyData{ProcessID: 123, SecretKey: []byte{0, 0, 1, 200}})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	for backend.Flush() == nil {
		msg, err := backend.Receive()
		q, ok := msg.(*pgproto3.Query)
		if err != nil || !ok || !strings.Contains(q.String, "publications") {
			return
		}
		if pg.stall.CompareAndSwap(true, false) {
			_, err := io.Copy(io.Discard, conn)
			pg.released <- err
			return
		}
		backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 0")})
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	}
}
