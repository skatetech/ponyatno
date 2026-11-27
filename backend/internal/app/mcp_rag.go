package app

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/modules/files"
	"boilerplate/internal/modules/health"
	"boilerplate/internal/modules/mcp"
	"boilerplate/internal/modules/rag"
	mw "boilerplate/internal/platform/middleware"
	"boilerplate/internal/shared/perm"
)

// wireMCPAndRAG connects MCP servers from mcp.json and builds the RAG pipeline.
func (a *App) wireMCPAndRAG(_ context.Context, _ files.Storage) error {
	servers, err := mcp.Load(a.Cfg.MCPConfigPath)
	if err != nil {
		return fmt.Errorf("MCP_CONFIG: %w", err)
	}
	a.MCP = mcp.NewService(servers, a.Tools, a.Audit, a.Metrics)

	if a.Cfg.RAG.Enabled {
		// Each stage is an interface: swap the chunker, embedder or vector
		// store here without touching the rest of the pipeline.
		a.RAG = rag.NewService(rag.NewRepository(a.Pool), a.Files, a.Jobs,
			rag.NewChunker(a.Cfg.RAG.ChunkSize, a.Cfg.RAG.ChunkOverlap),
			a.AI, rag.NewPgVectorStore(a.Pool), a.Locker, a.Audit,
			rag.Options{TopK: a.Cfg.RAG.TopK, MinScore: 0.1})
		a.RAG.RegisterJobs(a.Jobs)
		a.AI.SetRetriever(a.RAG)
	}
	return nil
}

func (a *App) mcpAndRAGPermissions() []perm.Def {
	// RAG permissions stay in the catalog even when the feature is off, so
	// toggling RAG_ENABLED never rewrites the role matrix.
	return append(append([]perm.Def{}, mcp.Permissions...), rag.Permissions...)
}

// runMCPBackground keeps MCP connections alive; a dead server never blocks startup.
func (a *App) runMCPBackground(ctx context.Context, run func(func(context.Context))) {
	run(a.MCP.Run)
}

func (a *App) registerMCPAndRAGHealth() {
	a.Health.Add("mcp", false, func(context.Context) health.Result {
		res := health.OK()
		if down := a.MCP.Unhealthy(); len(down) > 0 {
			res = health.Degraded("not connected: " + strings.Join(down, ", "))
		}
		res.Details = a.MCP.Servers()
		return res
	})
}

func (a *App) buildMCPAndRAGHandlers() {
	a.handlers.mcp = mcp.NewHandler(a.MCP)
	if a.RAG != nil {
		a.handlers.rag = rag.NewHandler(a.RAG)
	}
}

func (a *App) mcpAndRAGRoutes(r chi.Router, uploadLimit func(http.Handler) http.Handler) {
	a.handlers.mcp.Routes(r)
	if a.handlers.rag == nil {
		rag.DisabledRoutes(r)
		return
	}
	a.handlers.rag.Routes(r, uploadLimit, a.limit("ai", a.Cfg.Limits.AIPerMin, mw.ByUser))
}
