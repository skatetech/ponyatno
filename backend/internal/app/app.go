// Package app is the composition root shared by cmd/api and cmd/worker.
// Every dependency is constructed here explicitly, in order; there is no DI
// container. To add a module: build its repository/service/handler in New and
// mount its routes in Router.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	dbfs "boilerplate/db"
	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/auth"
	"boilerplate/internal/modules/files"
	"boilerplate/internal/modules/health"
	"boilerplate/internal/modules/items"
	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/modules/mcp"
	"boilerplate/internal/modules/permissions"
	"boilerplate/internal/modules/rag"
	"boilerplate/internal/modules/telegram"
	"boilerplate/internal/modules/users"
	"boilerplate/internal/platform/cache"
	"boilerplate/internal/platform/config"
	"boilerplate/internal/platform/db"
	"boilerplate/internal/platform/lock"
	"boilerplate/internal/platform/metrics"
	"boilerplate/internal/platform/observability"
	"boilerplate/internal/platform/pubsub"
	"boilerplate/internal/platform/queue"
	"boilerplate/internal/platform/ratelimit"
	"boilerplate/internal/platform/redisx"
	"boilerplate/internal/platform/sse"
	"boilerplate/internal/shared/tools"
)

type App struct {
	Cfg     *config.Config
	Pool    *pgxpool.Pool
	Redis   *redisx.Client
	Metrics *metrics.Metrics

	Cache    cache.Cache
	Limiter  ratelimit.Limiter
	Locker   lock.Locker
	Hub      *pubsub.Hub
	Queue    queue.Queue
	Registry *queue.Registry
	memQueue *queue.Memory // in-process fallback, local mode only
	asynqQ   *queue.Asynq

	Health *health.Handler
	SSE    *sse.Limiter

	Audit       *audit.Service
	Permissions *permissions.Service
	Tokens      *auth.Tokens
	Auth        *auth.Service
	Users       *users.Service
	Jobs        *jobs.Service
	Items       *items.Service
	Files       *files.Service
	Tools       *tools.Registry
	AI          *ai.Service
	MCP         *mcp.Service
	RAG         *rag.Service
	Agent       *agent.Service
	Assistant   *assistant.Service
	Tracer      *observability.Recorder

	TelegramClient *telegram.Client
	TelegramPoller *telegram.Poller

	handlers handlers
	closers  []func()
}

// New connects to infrastructure and wires all modules.
func New(ctx context.Context, cfg *config.Config) (*App, error) {
	a := &App{Cfg: cfg, Metrics: metrics.New(), Health: health.New()}

	// --- infrastructure ---
	pool, err := db.Connect(ctx, db.Options{URL: cfg.DatabaseURL, MaxConns: cfg.DBMaxConns, QueryTimeout: cfg.DBQueryTimeout})
	if err != nil {
		return nil, err
	}
	a.Pool = pool
	a.closers = append(a.closers, pool.Close)
	a.Metrics.RegisterDBPool(pool)
	if cfg.AutoMigrate {
		if err := db.Migrate(ctx, pool, dbfs.Migrations()); err != nil {
			a.Close()
			return nil, err
		}
	}

	rc, err := redisx.New(cfg.RedisURL)
	if err != nil {
		a.Close()
		return nil, fmt.Errorf("REDIS_URL: %w", err)
	}
	a.Redis = rc
	a.closers = append(a.closers, func() { _ = rc.Close() })
	if !rc.Configured() {
		slog.Warn("REDIS_URL is not set: cache, rate limits, locks and queue run in-process")
	}

	// --- Redis-backed primitives with fallbacks (ADR 0006) ---
	a.Cache = cache.NewRedis(rc)
	a.Limiter = ratelimit.NewFallback(ratelimit.NewRedis(rc), ratelimit.NewMemory())
	a.Hub = pubsub.NewHub(rc)
	locker := &lock.Fallback{Primary: lock.NewRedis(rc)}
	if cfg.IsLocal() {
		locker.Local = lock.NewMemory()
	}
	a.Locker = locker

	a.Registry = queue.NewRegistry()
	fq := &queue.Fallback{OnFallback: func(err error) {
		slog.Warn("queue: Redis unavailable, using in-process queue", "error", err.Error())
	}}
	if rc.Configured() {
		a.asynqQ = queue.NewAsynq(rc)
		fq.Primary = a.asynqQ
	}
	if cfg.IsLocal() {
		a.memQueue = queue.NewMemory(a.Registry, cfg.WorkerConcurrency)
		fq.Local = a.memQueue
	}
	a.Queue = fq
	a.Metrics.RegisterQueueDepth(func() map[string]int {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return a.Queue.Depth(ctx)
	})
	a.SSE = sse.NewLimiter(cfg.Limits.MaxSSEPerUser, a.Metrics)

	// --- modules ---
	a.Audit = audit.NewService(audit.NewRepository(pool), a.Queue)
	a.Audit.RegisterHandlers(a.Registry)

	a.Permissions = permissions.NewService(permissions.NewRepository(pool), a.Cache, a.Hub, a.Locker, a.Audit)

	a.Tokens = auth.NewTokens(cfg.JWTSecret, cfg.AccessTTL)
	// Login throttling state must survive a Redis outage.
	authState := &cache.Fallback{Up: rc.Up, Primary: a.Cache, Local: cache.NewMemory()}
	a.Auth = auth.NewService(auth.NewRepository(pool), auth.NewHasher(), a.Tokens, a.Permissions, a.Audit,
		a.Limiter, authState, auth.Options{RefreshTTL: cfg.RefreshTTL,
			RegistrationEnabled: cfg.RegistrationEnabled, EmailLimitPerMin: cfg.Limits.AuthPerMin})
	a.Auth.RegisterHandlers(a.Registry)

	a.Users = users.NewService(users.NewRepository(pool), a.Auth.Hasher(), a.Permissions, a.Audit)
	a.Jobs = jobs.NewService(jobs.NewRepository(pool), a.Queue, a.Registry, a.Hub, a.Metrics)
	a.Items = items.NewService(items.NewRepository(pool), a.Audit)

	storage, err := files.NewLocalStorage(cfg.FilesDir)
	if err != nil {
		a.Close()
		return nil, fmt.Errorf("FILES_DIR %q: %w", cfg.FilesDir, err)
	}
	a.Files = files.NewService(files.NewRepository(pool), storage, a.Audit, cfg.FilesMaxSize)

	if err := a.wireAI(ctx, storage); err != nil {
		a.Close()
		return nil, err
	}
	if err := a.wireAgent(); err != nil {
		a.Close()
		return nil, err
	}
	a.wireAssistant()
	a.wireTelegram()

	// --- permission catalog: every module registers its own definitions ---
	a.Permissions.Register(permissions.Permissions...)
	a.Permissions.Register(users.Permissions...)
	a.Permissions.Register(audit.Permissions...)
	a.Permissions.Register(items.Permissions...)
	a.Permissions.Register(files.Permissions...)
	a.Permissions.Register(jobs.Permissions...)
	a.Permissions.Register(a.aiPermissions()...)
	a.Permissions.Register(agent.Permissions...)
	a.Permissions.Register(assistant.Permissions...)
	if err := a.Permissions.Sync(ctx); err != nil {
		a.Close()
		return nil, fmt.Errorf("sync permissions: %w", err)
	}
	if cfg.SeedDevUsers {
		if err := a.SeedDevUsers(ctx); err != nil {
			a.Close()
			return nil, fmt.Errorf("seed dev users: %w", err)
		}
	}

	a.registerHealth()
	a.buildHandlers()
	return a, nil
}

// RunBackground starts loops every process needs: Redis health, the pub/sub
// bridge, cache invalidation and the in-process queue (local mode).
func (a *App) RunBackground(ctx context.Context) *sync.WaitGroup {
	var wg sync.WaitGroup
	run := func(fn func(context.Context)) {
		wg.Add(1)
		go func() { defer wg.Done(); fn(ctx) }()
	}
	run(a.Redis.Run)
	run(a.Hub.Run)
	run(a.Permissions.Run)
	if a.memQueue != nil {
		run(func(ctx context.Context) { _ = a.memQueue.Run(ctx) })
	}
	a.runAIBackground(ctx, run)
	a.runAgentBackground(ctx, run)
	run(a.Tracer.Run)
	return &wg
}

// RunWorker processes the Redis queue and schedules periodic tasks.
// It blocks until ctx is cancelled.
func (a *App) RunWorker(ctx context.Context) {
	var wg sync.WaitGroup
	sched := queue.NewScheduler(a.Queue, a.Locker)
	sched.Add(queue.Periodic{Name: jobs.TaskCleanup, Interval: time.Hour,
		Task: queue.Task{Type: jobs.TaskCleanup}, Opts: []queue.Option{queue.InQueue(queue.Low)}})
	sched.Add(queue.Periodic{Name: auth.TaskCleanup, Interval: time.Hour,
		Task: queue.Task{Type: auth.TaskCleanup}, Opts: []queue.Option{queue.InQueue(queue.Low)}})
	sched.Add(queue.Periodic{Name: assistant.TaskTick, Interval: time.Minute,
		Task: queue.Task{Type: assistant.TaskTick}, Opts: []queue.Option{queue.InQueue(queue.Low), queue.MaxRetry(1), queue.Timeout(2 * time.Minute)}})
	wg.Add(1)
	go func() { defer wg.Done(); sched.Run(ctx) }()
	if a.Redis.Configured() {
		w := queue.NewAsynqWorker(a.Redis, a.Registry, a.Cfg.WorkerConcurrency)
		wg.Add(1)
		go func() { defer wg.Done(); _ = w.Run(ctx) }()
	} else {
		slog.Warn("worker: REDIS_URL is not set, only the in-process queue is active")
	}
	if a.TelegramPoller != nil {
		wg.Add(1)
		go func() { defer wg.Done(); a.TelegramPoller.Run(ctx) }()
	}
	wg.Wait()
}

// Dev credentials for local development only (SEED_DEV_USERS is rejected in production).
const (
	DevAdminEmail    = "admin@local.dev"
	DevAdminPassword = "admin12345"
	DevUserEmail     = "user@local.dev"
	DevUserPassword  = "user12345"
)

func (a *App) SeedDevUsers(ctx context.Context) error {
	for _, u := range []struct{ email, pass, name, role string }{
		{DevAdminEmail, DevAdminPassword, "Admin", permissions.RoleAdmin},
		{DevUserEmail, DevUserPassword, "User", permissions.RoleUser},
	} {
		created, err := a.Auth.EnsureUser(ctx, u.email, u.pass, u.name, u.role)
		if err != nil {
			return err
		}
		if created {
			slog.Info("seeded dev user", "email", u.email, "role", u.role)
		}
	}
	return nil
}

func (a *App) registerHealth() {
	a.Health.Add("postgres", true, func(ctx context.Context) health.Result {
		if err := a.Pool.Ping(ctx); err != nil {
			return health.Down(err.Error())
		}
		return health.OK()
	})
	a.Health.Add("redis", false, func(ctx context.Context) health.Result {
		if !a.Redis.Configured() {
			return health.Degraded("REDIS_URL is not set; in-process fallbacks are active")
		}
		if err := a.Redis.Ping(ctx); err != nil {
			return health.Degraded("unreachable; in-process fallbacks are active")
		}
		return health.OK()
	})
	a.Health.Add("queue", false, func(ctx context.Context) health.Result {
		res := health.OK()
		if !a.Redis.Up() {
			if a.memQueue == nil {
				return health.Degraded("queue unavailable: enqueue returns 503 queue_unavailable")
			}
			res = health.Degraded("using in-process queue")
		}
		res.Details = a.Queue.Depth(ctx)
		return res
	})
	a.registerAIHealth()
	a.registerTelegramHealth()
}

func (a *App) Close() {
	for i := len(a.closers) - 1; i >= 0; i-- {
		a.closers[i]()
	}
}
