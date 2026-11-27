package app

import (
	"context"
	"fmt"

	"github.com/go-chi/chi/v5"

	"boilerplate/internal/modules/agent"
	"boilerplate/internal/modules/ai"
	mw "boilerplate/internal/platform/middleware"
)

// wireAgent builds the universal agent on top of the AI service, the shared
// tool registry (local + MCP tools), RAG, pub/sub and the permission
// service. Adapting it to a business case = agent.json + tools, not code here.
func (a *App) wireAgent() error {
	cfg, err := agent.LoadConfig(a.Cfg.AgentConfigPath)
	if err != nil {
		return fmt.Errorf("AGENT_CONFIG: %w", err)
	}
	var retriever ai.Retriever
	if a.RAG != nil {
		retriever = a.RAG
	}
	a.Agent = agent.NewService(agent.Deps{
		Repo: agent.NewRepository(a.Pool), Model: a.AI, Tools: a.Tools, RAG: retriever, PubSub: a.Hub,
		Perms: a.Permissions, Audit: a.Audit, Metrics: a.Metrics, Config: cfg, MaxConcurrent: a.Cfg.AI.MaxConcurrent * 4,
	})
	return nil
}

// runAgentBackground resumes executions abandoned by dead processes and
// expires approvals; it runs in the API and the worker alike.
func (a *App) runAgentBackground(_ context.Context, run func(func(context.Context))) {
	run(a.Agent.Run)
}

func (a *App) agentRoutes(r chi.Router) { a.handlers.agent.Routes(r) }

func (a *App) agentStreamRoutes(r chi.Router) {
	a.handlers.agent.StreamRoutes(r, a.limit("ai", a.Cfg.Limits.AIPerMin, mw.ByUser))
}
