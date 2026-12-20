//go:build integration

package main

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

func TestReadDBInterruptsServerQuery(t *testing.T) {
	dsn := os.Getenv("WATER_TEST_DSN")
	if dsn == "" {
		t.Skip("use scripts/test-catalog.ps1")
	}
	db, err := openReadDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, mode := range []string{"cancel", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			verifyReadInterruption(t, db, mode)
		})
	}
}

func verifyReadInterruption(t *testing.T, db *sql.DB, mode string) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}()
	var pid int
	if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	var query context.Context
	var cancel context.CancelFunc
	if mode == "deadline" {
		query, cancel = context.WithTimeout(ctx, time.Second)
	} else {
		query, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := conn.ExecContext(query, "SELECT pg_sleep(15)"); done <- err }()
	waitForSleep(t, ctx, db, pid, true)
	if mode == "deadline" {
		<-query.Done()
		if query.Err() != context.DeadlineExceeded {
			t.Fatal(query.Err())
		}
	} else {
		cancel()
	}
	start := time.Now()
	if err := <-done; err == nil {
		t.Fatal("slow read succeeded after cancellation")
	}
	waitForSleep(t, ctx, db, pid, false)
	t.Logf("PG stopped after %v", time.Since(start))
}

func waitForSleep(t *testing.T, ctx context.Context, db *sql.DB, pid int, want bool) {
	t.Helper()
	for {
		var active bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid=$1 AND state='active' AND wait_event='PgSleep')`, pid).Scan(&active)
		if err != nil {
			t.Fatal(err)
		}
		if active == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
