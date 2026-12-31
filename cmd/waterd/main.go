package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/netip"

	"slices"
	"strings"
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
	cfg, err := loadApplication()
	if err != nil {
		return err
	}
	addr := cfg.Listen
	endpoint, err := netip.ParseAddrPort(addr)
	if err != nil || !endpoint.Addr().IsLoopback() || endpoint.Port() == 0 || endpoint.Addr().Zone() != "" {
		return errors.New("WATER_LISTEN requires a loopback IP")
	}
	dsn, scope := cfg.DSN, cfg.Scope
	if strings.TrimSpace(dsn) == "" {
		return errors.New("require WATER_DSN")
	}
	clients, directory, err := cfg.configureClients(scope)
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
	db.SetMaxOpenConns(catalogConnections)
	return cfg.serveConfigured(db, dsn, addr, directory, clients)
}

func (cfg applicationSettings) serveConfigured(db *sql.DB, dsn, addr string, directory transport.Directory, clients []transport.Client) error {
	history, closeSource, err := cfg.openHistory(dsn, clients)
	if err != nil {
		return err
	}
	defer closeSource()
	counts, closeCounts, err := cfg.openCounts(dsn)
	if err != nil {
		return err
	}
	defer closeCounts()
	directory.CountSources = counts
	if err := directory.ConfigureSources(); err != nil {
		return err
	}
	store := postgres.Store{DB: db, ValidateTemplates: counts.ValidateTemplates, ValidateSources: directory.ValidateRegistrations}
	limits := task.Limits{Workers: 2, Pending: 32, Entries: 128, PayloadBytes: 2 << 20, Retention: 5 * time.Minute}
	for _, client := range clients {
		if client.Evolution {
			limits.Clients++
		}
	}
	authorize := transport.RunAccess(store, clients, history)
	if cfg.GatewaySocket != "" {
		limits.ByProject, limits.Clients = true, 2
		authorize = directory.ProjectRunAccess(store, history)
	}
	runs, err := task.NewRunner(limits, authorize, yi.ApplyContext)
	if err != nil {
		return err
	}
	defer runs.Close()
	directory.Store = store
	directory.Bindings = store
	checkDirectory := directory.ProjectExists != nil && slices.ContainsFunc(clients, func(c transport.Client) bool {
		return c.Directory
	})
	ready, drain := boundedReadiness(catalogConnections, func(ctx context.Context) error {
		return store.CheckReadiness(ctx, checkDirectory)
	})
	defer drain()
	server := http.Server{Addr: addr, Handler: http.NewCrossOriginProtection().Handler(directory.Routes(store, ready, clients, yi.ApplyContext, history, runs)),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: budget.Write, IdleTimeout: 30 * time.Second}
	if cfg.GatewaySocket != "" {
		return serveGateway(&server, cfg.GatewaySocket, directory.Gateway(server.Handler, clients[0]))
	}
	return serveHTTP(&server)
}

func (cfg applicationSettings) configureClients(scope string) ([]transport.Client, transport.Directory, error) {
	var directory transport.Directory
	if cfg.GatewaySocket != "" {
		scope = "gateway"
	}
	clients, err := transport.Clients(cfg.Permissions, scope)
	if err != nil {
		return nil, directory, err
	}
	if origin := cfg.InfraURL; origin != "" {
		projects, err := infra.NewProjects(origin)
		if err != nil {
			return nil, directory, err
		}
		directory.ProjectExists = projects.Exists
		directory.ProjectLookup = projects.Lookup
	}
	if raw := cfg.HTTPSources; raw != "" {
		directory.ObservationSources, err = httpobs.NewRegistry(raw)
		if err != nil {
			return nil, directory, err
		}
	}
	if err = cfg.configureGateway(&directory); err != nil {
		return nil, directory, err
	}
	if raw := cfg.ESSources; raw != "" {
		directory.SearchSources, err = elasticsearch.NewRegistry(raw)
		if err != nil {
			return nil, directory, err
		}
	}
	return clients, directory, nil
}

func (cfg applicationSettings) openCounts(catalogDSN string) (*source.CountRegistry, func(), error) {
	dsn, raw := cfg.AnalyticsDSN, cfg.PGSources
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

func (cfg applicationSettings) openHistory(dsn string, clients []transport.Client) (*task.History, func(), error) {
	mapping, sourceDSN := cfg.EvolutionSource, cfg.EvolutionDSN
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
		return c.Evolution && (cfg.GatewaySocket != "" || c.Name == history.Client && c.Scope == history.Scope)
	}) {
		closeSource()
		return nil, nil, errors.New("evolution source has no authorized client")
	}
	return history, closeSource, nil
}

// openReadDB sends a PostgreSQL cancel request when the operation context ends.
// Bound the wait for acknowledgement if the database becomes unreachable.
func openReadDB(dsn string) (*sql.DB, error) {
	cfg, err := databaseConfig(dsn)
	if err != nil {
		return nil, err
	}
	return stdlib.OpenDB(*cfg), nil
}

func databaseConfig(dsn string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	// pgx otherwise sends this libpq-only option as a server parameter.
	if mode, present := cfg.RuntimeParams["gssencmode"]; present {
		if mode != "disable" {
			return nil, errors.New("unsupported PostgreSQL GSS encryption mode")
		}
		delete(cfg.RuntimeParams, "gssencmode")
	}
	cfg.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: conn, DeadlineDelay: 2 * time.Second}
	}
	return cfg, nil
}
