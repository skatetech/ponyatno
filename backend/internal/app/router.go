package app

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/assistant"
	"boilerplate/internal/modules/audit"
	"boilerplate/internal/modules/auth"
	"boilerplate/internal/modules/files"
	"boilerplate/internal/modules/items"
	"boilerplate/internal/modules/jobs"
	"boilerplate/internal/modules/mcp"
	"boilerplate/internal/modules/permissions"
	"boilerplate/internal/modules/rag"
	"boilerplate/internal/modules/users"
	"boilerplate/internal/platform/httpx"
	mw "boilerplate/internal/platform/middleware"
	"boilerplate/internal/shared/apperr"
)

type handlers struct {
	auth        *auth.Handler
	users       *users.Handler
	permissions *permissions.Handler
	audit       *audit.Handler
	items       *items.Handler
	files       *files.Handler
	jobs        *jobs.Handler
	ai          *ai.Handler
	mcp         *mcp.Handler
	rag         *rag.Handler
	agent       *agent.Handler
	assistant   *assistant.Handler
}

func (a *App) buildHandlers() {
	a.handlers = handlers{
		auth: auth.NewHandler(a.Auth, auth.CookieOptions{Secure: a.Cfg.CookieSecure, SameSite: a.Cfg.CookieSameSite,
			Domain: a.Cfg.CookieDomain, AllowedOrigins: a.Cfg.CORSOrigins}),
		users:       users.NewHandler(a.Users),
		permissions: permissions.NewHandler(a.Permissions),
		audit:       audit.NewHandler(a.Audit),
		items:       items.NewHandler(a.Items),
		files:       files.NewHandler(a.Files),
		jobs:        jobs.NewHandler(a.Jobs, a.SSE),
		agent:       agent.NewHandler(a.Agent, a.SSE),
		assistant:   assistant.NewHandler(a.Assistant),
	}
	a.handlers.auth.SetTelegramLogin(a.Cfg.Telegram.Token, a.Cfg.Telegram.BotUsername, a.Cfg.AdminTelegramIDs, telegramStore{assistant.NewRepository(a.Pool)})
	a.buildAIHandlers()
}

// limit builds a per-minute rate limit middleware for a scope.
func (a *App) limit(scope string, perMin int, key mw.KeyFunc) func(http.Handler) http.Handler {
	return mw.RateLimit(a.Limiter, a.Metrics, scope, perMin, time.Minute, key)
}

// Router builds the HTTP handler with the full middleware chain.
func (a *App) Router() http.Handler {
	cfg := a.Cfg
	h := a.handlers
	r := chi.NewRouter()
	r.Use(mw.RequestMeta(cfg.TrustedProxies))
	r.Use(mw.Recover)
	r.Use(mw.Observe(a.Metrics))
	r.Use(mw.SecurityHeaders(cfg.CookieSecure))
	r.Use(mw.CORS(cfg.CORSOrigins))

	r.Get("/healthz", a.Health.Live)
	r.Get("/readyz", a.Health.Ready)
	r.Handle("/metrics", a.Metrics.Handler())

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, r, apperr.New(http.StatusNotFound, "not_found", "route not found"))
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, r, apperr.New(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
	})

	authn := mw.Auth(a.Tokens, a.Permissions)
	perUser := a.limit("user", cfg.Limits.UserPerMin, mw.ByUser)
	authLimit := a.limit("auth", cfg.Limits.AuthPerMin, mw.ByIP)
	uploadLimit := a.limit("upload", cfg.Limits.UploadPerMin, mw.ByUser)

	r.Route("/api/v1", func(api chi.Router) {
		api.Use(mw.BodyLimit(cfg.Limits.BodyLimit, cfg.FilesMaxSize+(1<<20)))
		api.Use(a.limit("ip", cfg.Limits.GlobalIPPerMin, mw.ByIP))

		// Regular request/response endpoints: load shedding + timeout.
		api.Group(func(r chi.Router) {
			r.Use(mw.LoadShed(cfg.Limits.MaxInFlight, a.Metrics))
			r.Use(mw.Timeout(cfg.Limits.RequestTimeout))
			h.auth.PublicRoutes(r, authLimit)
			h.assistant.PublicRoutes(r)
			r.Group(func(r chi.Router) {
				r.Use(authn, perUser)
				h.auth.Routes(r)
				h.users.Routes(r)
				h.permissions.Routes(r)
				h.audit.Routes(r)
				h.items.Routes(r)
				h.assistant.Routes(r)
				h.files.Routes(r, uploadLimit)
				h.jobs.Routes(r)
				a.aiRoutes(r, uploadLimit)
				a.agentRoutes(r)
			})
		})

		// Long-lived SSE streams: no timeout, capped per user instead.
		api.Group(func(r chi.Router) {
			r.Use(authn, perUser)
			h.jobs.StreamRoutes(r)
			a.aiStreamRoutes(r)
			a.agentStreamRoutes(r)
		})
	})
	return r
}
