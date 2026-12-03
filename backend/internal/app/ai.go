package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/modules/ai"
	"boilerplate/internal/modules/files"
	"boilerplate/internal/modules/health"
	"boilerplate/internal/modules/items"
	"boilerplate/internal/platform/config"
	mw "boilerplate/internal/platform/middleware"
	"boilerplate/internal/platform/observability"
	"boilerplate/internal/shared/pagination"
	"boilerplate/internal/shared/perm"
	"boilerplate/internal/shared/reqctx"
	"boilerplate/internal/shared/tools"
)

// wireAI builds the tool registry, AI providers and (in later stages) MCP and RAG.
func (a *App) wireAI(ctx context.Context, storage files.Storage) error {
	cfg := a.Cfg
	a.Tools = tools.NewRegistry()
	a.registerLocalTools()

	chat, embed, err := ai.NewProviders(cfg.AI)
	if err != nil {
		return err
	}
	// LLM observability: record appeal-pipeline calls locally and (optionally)
	// export to Langfuse. The decorator is transparent to the AI service.
	a.Tracer = observability.NewRecorder(a.Pool, cfg.Langfuse)
	chat = observability.WrapProvider(chat, a.Tracer, cfg.AI.PriceInPerMTok, cfg.AI.PriceOutPerMTok)
	embed = observability.WrapProvider(embed, a.Tracer, cfg.AI.PriceInPerMTok, cfg.AI.PriceOutPerMTok)
	a.AI = ai.NewService(chat, embed, a.Tools, ai.NewUsageRepository(a.Pool), a.Cache, a.Metrics, ai.Options{
		Timeout: cfg.AI.Timeout, MaxConcurrent: cfg.AI.MaxConcurrent, MaxRetries: cfg.AI.MaxRetries,
		MaxToolIters: cfg.AI.MaxToolIters, MaxTokens: cfg.AI.MaxTokens, DailyTokenLimit: cfg.AI.DailyTokenLimit,
		CacheTTL: cfg.AI.CacheTTL, PriceInPerMTok: cfg.AI.PriceInPerMTok, PriceOutPerMTok: cfg.AI.PriceOutPerMTok,
	})
	a.AI.RegisterJobs(a.Jobs)
	return a.wireMCPAndRAG(ctx, storage)
}

// registerLocalTools is where Go functions become tools the model can call:
// one function + one registration. The permission decides who may use it.
func (a *App) registerLocalTools() {
	a.Tools.MustRegister(tools.Tool{
		Name:        "current_time",
		Description: "Returns the current date and time. Defaults to Asia/Yakutsk (UTC+9). Optional explicit IANA timezone.",
		Permission:  ai.PermUse,
		Schema:      json.RawMessage(`{"type":"object","properties":{"timezone":{"type":"string","description":"IANA timezone name"}}}`),
		Handler: func(_ context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Timezone string `json:"timezone"`
			}
			_ = json.Unmarshal(args, &in)
			loc := time.FixedZone(config.AssistantTimezone, 9*60*60)
			if in.Timezone != "" {
				l, err := time.LoadLocation(in.Timezone)
				if err != nil {
					return "", fmt.Errorf("unknown timezone %q", in.Timezone)
				}
				loc = l
			}
			return time.Now().In(loc).Format("2006-01-02 15:04:05 MST"), nil
		},
	})
	a.Tools.MustRegister(tools.Tool{
		Name:        "list_my_items",
		Description: "Lists the current user's items (title and status). Optional status filter: todo, in_progress, done.",
		Permission:  items.PermRead,
		Schema:      json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["todo","in_progress","done"]}}}`),
		Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct {
				Status string `json:"status"`
			}
			_ = json.Unmarshal(args, &in)
			// Tools run as the calling user: ownership rules apply as usual.
			p := reqctx.PrincipalFrom(ctx)
			list, total, err := a.Items.List(ctx, p, items.Filter{Status: in.Status}, false, pagination.Params{Page: 1, PerPage: 20})
			if err != nil {
				return "", err
			}
			if total == 0 {
				return "The user has no items.", nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%d item(s):\n", total)
			for _, it := range list {
				fmt.Fprintf(&b, "- %s [%s]\n", it.Title, it.Status)
			}
			return b.String(), nil
		},
	})
}

func (a *App) aiPermissions() []perm.Def {
	return append(append([]perm.Def{}, ai.Permissions...), a.mcpAndRAGPermissions()...)
}

func (a *App) runAIBackground(ctx context.Context, run func(func(context.Context))) {
	a.runMCPBackground(ctx, run)
}

func (a *App) registerAIHealth() {
	a.Health.Add("ai", false, func(context.Context) health.Result {
		p := a.AI.ChatProvider()
		details := map[string]string{"provider": p.Name(), "model": p.Model(), "embed_provider": a.AI.EmbedProvider().Name()}
		res := health.OK()
		if err := p.Ready(); err != nil {
			res = health.Degraded(err.Error())
		} else if st := a.AI.BreakerState(); st != "closed" {
			res = health.Degraded("circuit breaker is " + string(st))
		}
		res.Details = details
		return res
	})
	a.registerMCPAndRAGHealth()
}

func (a *App) buildAIHandlers() {
	a.handlers.ai = ai.NewHandler(a.AI, a.Jobs, a.SSE)
	a.buildMCPAndRAGHandlers()
}

func (a *App) aiRoutes(r chi.Router, uploadLimit func(http.Handler) http.Handler) {
	a.handlers.ai.Routes(r, a.limit("ai", a.Cfg.Limits.AIPerMin, mw.ByUser))
	a.mcpAndRAGRoutes(r, uploadLimit)
}

func (a *App) aiStreamRoutes(r chi.Router) {
	a.handlers.ai.StreamRoutes(r, a.limit("ai", a.Cfg.Limits.AIPerMin, mw.ByUser))
}
