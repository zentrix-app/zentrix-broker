// Package module wires broker-svc so it runs as its own binary or inside a combined one.
package module

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-broker/pkg/core/app"
	"github.com/zentrix-app/zentrix-broker/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-broker/pkg/core/database"
	"github.com/zentrix-app/zentrix-broker/pkg/core/logger"
	"github.com/zentrix-app/zentrix-broker/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-broker/pkg/core/security"
	"github.com/zentrix-app/zentrix-broker/internal/config"
	"github.com/zentrix-app/zentrix-broker/internal/http"
	"github.com/zentrix-app/zentrix-broker/internal/registry"
	"github.com/zentrix-app/zentrix-broker/internal/repository"
	"github.com/zentrix-app/zentrix-broker/internal/service"
)

// Module is the broker ingestion bounded context: webhooks, statements and rebate events.
type Module struct {
	cfg          *config.Config
	log          logger.Logger
	pool         *pgxpool.Pool
	poolOwned    bool
	jwtManager   *security.JWTManager
	handler      *http.BrokerHandler
	purge        *http.PurgeHandler
	puller       *service.StatementPuller
	outboxWorker *database.OutboxWorker
	brokers      *registry.Registry

	stopWorkers context.CancelFunc
	workersDone chan struct{}
}

var _ app.Module = (*Module)(nil)

// Option configures the broker module.
type Option func(*options)

type options struct {
	pool *pgxpool.Pool
	pub  messaging.Publisher
}

// WithDatabase allows sharing an existing database pool.
func WithDatabase(pool *pgxpool.Pool) Option {
	return func(o *options) {
		o.pool = pool
	}
}

// WithPublisher allows injecting a shared publisher.
func WithPublisher(pub messaging.Publisher) Option {
	return func(o *options) {
		o.pub = pub
	}
}

// New loads the broker config from the environment and wires every dependency.
func New(opts ...Option) (*Module, error) {
	var opt options
	for _, fn := range opts {
		fn(&opt)
	}

	cfg := config.LoadConfig()
	appLogger := logger.NewZapLogger(logger.InitLogger(logger.LoggerConfig{
		Level:  cfg.Logger.Level,
		Stdout: cfg.Logger.Stdout,
		StSkip: 1,
	}))
	appLogger.Info("starting broker adapter service",
		logger.String("port", cfg.Server.Port),
		logger.String("env", cfg.Environment),
	)

	jwtManager, err := security.NewVerifierFromEnv()
	if err != nil {
		return nil, fmt.Errorf("init jwt verifier: %w", err)
	}

	var cipher *security.Cipher
	if cfg.DataEncryptionKey != "" {
		if cipher, err = security.NewCipherFromBase64(cfg.DataEncryptionKey); err != nil {
			return nil, fmt.Errorf("DATA_ENCRYPTION_KEY: %w", err)
		}
	}

	var pool *pgxpool.Pool
	var poolOwned bool
	if opt.pool != nil {
		pool = opt.pool
	} else {
		// Without the database no account can be resolved, so do not start half-working.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var err error
		pool, err = database.InitDatabase(ctx, database.DatabaseConfig{
			Host:            cfg.Database.Host,
			Port:            cfg.Database.Port,
			User:            cfg.Database.User,
			Password:        cfg.Database.Password,
			DBName:          cfg.Database.DBName,
			SSLMode:         cfg.Database.SSLMode,
			MaxOpenConns:    cfg.Database.MaxOpenConns,
			MaxIdleConns:    cfg.Database.MaxIdleConns,
			ConnMaxLifetime: time.Duration(cfg.Database.ConnMaxLifetimeMinutes) * time.Minute,
		})
		if err != nil {
			return nil, fmt.Errorf("database connection failed: %w", err)
		}
		poolOwned = true
		appLogger.Info("database connected successfully")
	}

	connections := repository.NewBrokerConnectionRepository(pool)
	brokers := registry.New(cfg, connections, cipher, appLogger)
	// Serving env entries without knowing which tenants are suspended would not be safe.
	if err := brokers.Refresh(context.Background()); err != nil {
		if poolOwned {
			_ = database.CloseDatabase(pool)
		}
		return nil, fmt.Errorf("load broker connections: %w", err)
	}

	// A private bus has no subscribers here and would lose events; without a shared bus they stay PENDING.
	pub := opt.pub
	if pub == nil {
		appLogger.Warn("no cross-process event bus configured: rebate events stay PENDING in outbox_messages until the combined server (cmd/server) publishes them")
	}

	var outboxWorker *database.OutboxWorker
	var procOpts []service.ProcessorOption
	if pool != nil {
		outboxRepo := database.NewOutboxRepository(pool)
		procOpts = append(procOpts, service.WithOutbox(outboxRepo))
		outboxWorker = database.NewOutboxWorker(contracts.ServiceBroker, outboxRepo, pub, nil, appLogger, 1*time.Second)
	}

	processor := service.NewProcessor(repository.NewStore(pool), pub, appLogger, procOpts...)
	submissions := service.NewSubmissions(repository.NewSubmissionRepository(pool), processor)
	puller := &service.StatementPuller{
		Sources:     brokers,
		Fetcher:     service.HTTPFetcher{Guarded: service.NewGuardedClient(cfg.Local)},
		Processor:   processor,
		PullHourUTC: cfg.StatementPullHourUTC,
		Logger:      appLogger,
		AutoPull:    connections.StatementAutoPull,
	}
	if len(cfg.Statements) == 0 {
		appLogger.Warn("BROKER_STATEMENT_SOURCES is empty: only brokers from broker_connections are pulled daily")
	}
	if len(cfg.Webhooks) == 0 {
		appLogger.Warn("BROKER_WEBHOOK_SECRETS is empty: only brokers from broker_connections can send webhooks")
	}

	return &Module{
		cfg:          cfg,
		log:          appLogger,
		pool:         pool,
		poolOwned:    poolOwned,
		jwtManager:   jwtManager,
		handler:      http.NewBrokerHandler(processor, puller, submissions, brokers, http.NewAuditor(pool), appLogger),
		purge:        http.NewPurgeHandler(repository.NewPurgeRepository(pool), cfg.TestCodes, appLogger),
		puller:       puller,
		outboxWorker: outboxWorker,
		brokers:      brokers,
	}, nil
}

func (m *Module) Name() string { return "broker" }

// ServerConfig is how broker-svc serves HTTP when it runs alone.
func (m *Module) ServerConfig() app.Config {
	return app.Config{
		Addr:           ":" + m.cfg.Server.Port,
		ReadBufferSize: m.cfg.Server.ReadBufferSize,
		Logger:         m.log,
	}
}

func (m *Module) Mount(e *echo.Echo) {
	http.SetupRoutes(e, m.handler, m.purge, m.log, m.jwtManager, m.brokers, http.AdminAccess(m.pool, m.log))
}

// Start refreshes the broker connections and pulls yesterday's statement of every source, once a day.
func (m *Module) Start(ctx context.Context) error {
	if m.outboxWorker != nil {
		m.outboxWorker.Start(ctx)
	}
	workCtx, cancel := context.WithCancel(ctx)
	m.stopWorkers = cancel
	m.workersDone = make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { m.brokers.Run(workCtx, m.cfg.ConnectionRefresh) })
	wg.Go(func() { m.puller.Run(workCtx, 15*time.Minute) })
	go func() {
		wg.Wait()
		close(m.workersDone)
	}()
	return nil
}

func (m *Module) Stop(ctx context.Context) error {
	if m.outboxWorker != nil {
		m.outboxWorker.Stop()
	}
	var errs []error
	if m.stopWorkers != nil {
		m.stopWorkers()
		select {
		case <-m.workersDone:
		case <-ctx.Done():
			errs = append(errs, fmt.Errorf("broker workers did not stop: %w", ctx.Err()))
		}
	}
	if m.poolOwned && m.pool != nil {
		errs = append(errs, database.CloseDatabase(m.pool))
	}
	_ = m.log.Sync()
	return errors.Join(errs...)
}
