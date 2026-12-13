package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/transport"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}

func serve() error {
	dsn, token, scope := os.Getenv("WATER_DSN"), os.Getenv("WATER_TOKEN"), os.Getenv("WATER_SCOPE")
	if dsn == "" {
		return errors.New("require WATER_DSN")
	}
	clients, err := transport.Clients(os.Getenv("WATER_CLIENTS"), scope, token)
	if err != nil {
		return err
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return errors.New("invalid WATER_DSN")
	}
	defer func() {
		if db.Close() != nil {
			log.Print("database close failed")
		}
	}()
	db.SetMaxOpenConns(8)
	addr := os.Getenv("WATER_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:8096"
	}
	ready := func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, "SELECT v.body,p.scope_ref,p.id FROM publications p JOIN definition_versions v ON p.version_id=v.id LIMIT 0")
		return err
	}
	server := http.Server{Addr: addr, Handler: transport.Routes(postgres.Store{DB: db}, ready, clients),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	return server.ListenAndServe()
}
