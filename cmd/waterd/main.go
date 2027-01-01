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
	"sync"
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
	metadata := postgres.Store{DB: db}
	checkDirectory := slices.ContainsFunc(clients, func(c transport.Client) bool {
		return c.Directory
	})
	ready, drain := boundedReadiness(catalogConnections, func(ctx context.Context) error {
		return metadata.CheckReadiness(ctx, checkDirectory)
	})
	defer drain()

	handler, closeBusiness, err := cfg.businessRoutes(db, dsn, directory, clients, ready)
	if err != nil {
		return err
	}
	defer closeBusiness()
	server := http.Server{Addr: addr, Handler: http.NewCrossOriginProtection().Handler(handler),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: budget.Write, IdleTimeout: 30 * time.Second}
	if cfg.GatewaySocket != "" {
		return serveGateway(&server, cfg.GatewaySocket, directory.Gateway(server.Handler, clients[0]))
	}
	return serveHTTP(&server)
}

func (cfg applicationSettings) businessRoutes(db *sql.DB, dsn string, directory transport.Directory, clients []transport.Client, ready func(context.Context) error) (http.Handler, func(), error) {
	closeSources := cfg.deferBusinessSources(&directory, dsn, clients)
	if err := directory.ConfigureSources(); err != nil {
		closeSources()
		return nil, func() {}, err
	}
	store := postgres.Store{DB: db, ValidateTemplates: directory.CountSources.ValidateTemplates, ValidateSources: directory.ValidateRegistrations}
	limits := task.Limits{Workers: 2, Pending: 32, Entries: 128, PayloadBytes: 2 << 20, Retention: 5 * time.Minute}
	for _, client := range clients {
		if client.Evolution {
			limits.Clients++
		}
	}
	authorize := directory.DeferredRunAccess(store, clients, cfg.GatewaySocket != "")
	if cfg.GatewaySocket != "" {
		limits.ByProject, limits.Clients = true, 2
	}
	runs, err := task.NewRunner(limits, authorize, yi.ApplyContext)
	if err != nil {
		closeSources()
		return nil, func() {}, err
	}
	directory.Store = store
	directory.Bindings = store
	return directory.Routes(store, ready, clients, yi.ApplyContext, nil, runs), func() {
		runs.Close()
		closeSources()
	}, nil
}

func (cfg applicationSettings) configureClients(scope string) ([]transport.Client, transport.Directory, error) {
	var directory transport.Directory
	if cfg.GatewaySocket != "" {
		scope = "gateway"
	}
	var clients []transport.Client
	var err error
	if scope == "" {
		clients, err = transport.LocalClients(cfg.Permissions)
	} else {
		clients, err = transport.Clients(cfg.Permissions, scope)
	}
	if err != nil {
		return nil, directory, err
	}
	if origin := cfg.InfraURL; origin != "" {
		projectClient := sync.OnceValues(func() (*infra.Projects, error) {
			return infra.NewProjects(origin)
		})
		directory.ProjectLookup = func(ctx context.Context, project string) (infra.Registration, error) {
			projects, err := projectClient()
			if err != nil {
				return infra.Registration{}, err
			}
			return projects.Lookup(ctx, project)
		}
		directory.ProjectExists = func(ctx context.Context, project string) (bool, error) {
			info, err := directory.ProjectLookup(ctx, project)
			return info.Exists, err
		}
	}
	return clients, directory, nil
}

func (cfg applicationSettings) networkObservationSources(lookup func(context.Context, string) (infra.Registration, error)) *httpobs.Registry {
	d := transport.Directory{ProjectLookup: lookup}
	if raw := cfg.HTTPSources; raw != "" {
		sources, err := httpobs.NewRegistry(raw)
		if err != nil {
			log.Print("water_optional_source_unavailable source=http")
		} else {
			d.ObservationSources = sources
		}
	}
	if err := cfg.configureGateway(&d); err != nil {
		log.Print("water_optional_source_unavailable source=mcp")
	}
	return d.ObservationSources
}

func (cfg applicationSettings) searchSources() *elasticsearch.Registry {
	if cfg.ESSources == "" {
		return nil
	}
	sources, err := elasticsearch.NewRegistry(cfg.ESSources)
	if err != nil {
		log.Print("water_optional_source_unavailable source=elasticsearch")
	}
	return sources
}

func (cfg applicationSettings) deferBusinessSources(d *transport.Directory, dsn string, clients []transport.Client) func() {
	settings := sync.OnceValues(cfg.readSourceSettings)
	d.ObservationSources = httpobs.DeferredRegistry(sync.OnceValue(func() *httpobs.Registry {
		effective, err := settings()
		if err != nil {
			log.Print("water_optional_source_unavailable source=http_mcp config=sources_file")
			return nil
		}
		return effective.networkObservationSources(d.ProjectLookup)
	}))
	d.SearchSources = elasticsearch.DeferredRegistry(sync.OnceValue(func() *elasticsearch.Registry {
		effective, err := settings()
		if err != nil {
			log.Print("water_optional_source_unavailable source=elasticsearch config=sources_file")
			return nil
		}
		return effective.searchSources()
	}))
	history, closeHistory := deferredSource("evolution_postgres", func() (*task.History, func(), error) {
		effective, err := settings()
		if err != nil {
			return nil, nil, err
		}
		return effective.openHistory(dsn, clients)
	})
	counts, closeCounts := deferredSource("analytics_postgres", func() (*source.CountRegistry, func(), error) {
		effective, err := settings()
		if err != nil {
			return nil, nil, err
		}
		return effective.openCounts(dsn)
	})
	d.EvolutionHistory = history
	d.CountSources = source.DeferredCountRegistry(counts)
	return func() {
		closeCounts()
		closeHistory()
	}
}

func deferredSource[T any](name string, open func() (*T, func(), error)) (func() *T, func()) {
	var once sync.Once
	var value *T
	var closeSource func()
	return func() *T {
			once.Do(func() {
				var err error
				value, closeSource, err = open()
				if err != nil {
					log.Print("water_optional_source_unavailable source=" + name)
				}
			})
			return value
		}, func() {
			once.Do(func() {})
			if closeSource != nil {
				closeSource()
			}
		}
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
		return c.Evolution && (cfg.GatewaySocket != "" || c.Name == history.Client && (c.Scope == "" || c.Scope == history.Scope))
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
