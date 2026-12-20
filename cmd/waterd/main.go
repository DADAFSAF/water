package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/DADAFSAF/water/internal/adapter/yi"
	"github.com/DADAFSAF/water/internal/budget"
	"github.com/DADAFSAF/water/internal/source/elasticsearch"
	"github.com/DADAFSAF/water/internal/source/httpobs"
	"github.com/DADAFSAF/water/internal/source/infra"
	source "github.com/DADAFSAF/water/internal/source/postgres"
	"github.com/DADAFSAF/water/internal/storage/postgres"
	"github.com/DADAFSAF/water/internal/task"
	"github.com/DADAFSAF/water/internal/transport"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/stdlib"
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
	clients, directory, err := configureClients(scope, token)
	if err != nil {
		return err
	}
	db, err := openReadDB(dsn)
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
	return serveConfigured(db, dsn, addr, directory, clients, ready)
}

func serveConfigured(db *sql.DB, dsn, addr string, directory transport.Directory, clients []transport.Client, ready func(context.Context) error) error {
	history, closeSource, err := openHistory(dsn, clients)
	if err != nil {
		return err
	}
	defer closeSource()
	counts, closeCounts, err := openCounts(dsn)
	if err != nil {
		return err
	}
	defer closeCounts()
	directory.CountSources = counts
	store := postgres.Store{DB: db, ValidateTemplates: counts.ValidateTemplates, ValidateSources: directory.ValidateSources}
	limits := task.Limits{Workers: 2, Pending: 32, Entries: 128, PayloadBytes: 2 << 20, Retention: 5 * time.Minute}
	for _, client := range clients {
		if client.Evolution {
			limits.Clients++
		}
	}
	runs, err := task.NewRunner(limits, transport.RunAccess(store, clients, history), yi.ApplyContext)
	if err != nil {
		return err
	}
	defer runs.Close()
	directory.Store = store
	directory.Bindings = store
	server := http.Server{Addr: addr, Handler: directory.Routes(store, ready, clients, yi.ApplyContext, history, runs),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: budget.Write, IdleTimeout: 30 * time.Second}
	return server.ListenAndServe()
}

func configureClients(scope, token string) ([]transport.Client, transport.Directory, error) {
	var directory transport.Directory
	clients, err := transport.Clients(os.Getenv("WATER_CLIENTS"), scope, token)
	if err != nil {
		return nil, directory, err
	}
	if origin := os.Getenv("WATER_INFRA_URL"); origin != "" {
		projects, err := infra.NewProjects(origin)
		if err != nil {
			return nil, directory, err
		}
		directory.ProjectExists = projects.Exists
	}
	if raw := os.Getenv("WATER_HTTP_SOURCES"); raw != "" {
		directory.ObservationSources, err = httpobs.NewRegistry(raw)
		if err != nil {
			return nil, directory, err
		}
	}
	if raw := os.Getenv("WATER_ES_SOURCES"); raw != "" {
		directory.SearchSources, err = elasticsearch.NewRegistry(raw)
		if err != nil {
			return nil, directory, err
		}
	}
	return clients, directory, nil
}

func openCounts(catalogDSN string) (*source.CountRegistry, func(), error) {
	dsn, raw := os.Getenv("WATER_ANALYTICS_DSN"), os.Getenv("WATER_PG_SOURCES")
	if dsn == "" && raw == "" {
		return nil, func() {}, nil
	}
	if dsn == "" || raw == "" || dsn == catalogDSN {
		return nil, nil, errors.New("require a separate PostgreSQL analytics source and registry")
	}
	db, err := openReadDB(dsn)
	if err != nil {
		return nil, nil, errors.New("invalid WATER_ANALYTICS_DSN")
	}
	closeDB := func() {
		if db.Close() != nil {
			log.Print("analytics source close failed")
		}
	}
	db.SetMaxOpenConns(8)
	counts, err := source.NewCountRegistry(db, raw)
	if err != nil {
		closeDB()
		return nil, nil, err
	}
	return counts, closeDB, nil
}

func openHistory(dsn string, clients []transport.Client) (*task.History, func(), error) {
	mapping, sourceDSN := os.Getenv("WATER_EVOLUTION_SOURCE"), os.Getenv("WATER_EVOLUTION_DSN")
	if mapping == "" && sourceDSN == "" {
		return nil, func() {}, nil
	}
	if mapping == "" || sourceDSN == "" || sourceDSN == dsn {
		return nil, nil, errors.New("require a separate evolution source and mapping")
	}
	external, err := openReadDB(sourceDSN)
	if err != nil {
		return nil, nil, errors.New("invalid evolution source")
	}
	closeSource := func() {
		if external.Close() != nil {
			log.Print("source close failed")
		}
	}
	external.SetMaxOpenConns(4)
	history, err := source.NewHistory(external, mapping)
	if err != nil {
		closeSource()
		return nil, nil, err
	}
	if !slices.ContainsFunc(clients, func(c transport.Client) bool {
		return c.Evolution && c.Name == history.Client && c.Scope == history.Scope
	}) {
		closeSource()
		return nil, nil, errors.New("evolution source has no authorized client")
	}
	return history, closeSource, nil
}

// openReadDB sends a PostgreSQL cancel request when the operation context ends.
// Bound the wait for acknowledgement if the database becomes unreachable.
func openReadDB(dsn string) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: conn, DeadlineDelay: 2 * time.Second}
	}
	return stdlib.OpenDB(*cfg), nil
}
