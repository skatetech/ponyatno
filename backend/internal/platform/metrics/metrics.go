// Package metrics exposes Prometheus metrics for the API and worker.
package metrics

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	Registry *prometheus.Registry

	HTTPRequests *prometheus.CounterVec
	HTTPDuration *prometheus.HistogramVec
	HTTPInFlight prometheus.Gauge
	RateLimited  *prometheus.CounterVec
	Shed         prometheus.Counter
	AIRequests   *prometheus.CounterVec
	AITokens     *prometheus.CounterVec
	SSEActive    prometheus.Gauge
	JobsTotal    *prometheus.CounterVec
	MCPCalls     *prometheus.CounterVec

	AgentExecutions *prometheus.CounterVec
	AgentToolCalls  *prometheus.CounterVec
	AgentDuration   prometheus.Histogram
}

func New() *Metrics {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	m := &Metrics{
		Registry: reg,
		HTTPRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total", Help: "HTTP requests by method, route and status."},
			[]string{"method", "route", "status"}),
		HTTPDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "http_request_duration_seconds", Help: "HTTP request latency.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}},
			[]string{"method", "route"}),
		HTTPInFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "http_in_flight_requests", Help: "Requests currently being served."}),
		RateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_rate_limited_total", Help: "Requests rejected with 429 by limiter scope."},
			[]string{"scope"}),
		Shed: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "http_load_shed_total", Help: "Requests rejected with 503 by load shedding."}),
		AIRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ai_requests_total", Help: "AI provider calls by provider, kind and outcome."},
			[]string{"provider", "kind", "outcome"}),
		AITokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ai_tokens_total", Help: "AI tokens by direction."}, []string{"direction"}),
		SSEActive: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "sse_active_connections", Help: "Open SSE streams."}),
		JobsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobs_total", Help: "Background tasks by type and outcome."}, []string{"type", "outcome"}),
		MCPCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mcp_tool_calls_total", Help: "MCP tool calls by server and outcome."},
			[]string{"server", "outcome"}),
		AgentExecutions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_executions_total", Help: "Agent executions by final status."}, []string{"status"}),
		AgentToolCalls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_tool_calls_total", Help: "Agent tool calls by source and outcome."},
			[]string{"source", "outcome"}),
		AgentDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "agent_execution_active_seconds", Help: "Active time of finished agent executions.",
			Buckets: []float64{.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600}}),
	}
	reg.MustRegister(m.HTTPRequests, m.HTTPDuration, m.HTTPInFlight, m.RateLimited, m.Shed,
		m.AIRequests, m.AITokens, m.SSEActive, m.JobsTotal, m.MCPCalls,
		m.AgentExecutions, m.AgentToolCalls, m.AgentDuration)
	return m
}

// RegisterDBPool exports pgx pool gauges.
func (m *Metrics) RegisterDBPool(pool *pgxpool.Pool) {
	gauge := func(name, help string, fn func() float64) {
		m.Registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: name, Help: help}, fn))
	}
	gauge("db_pool_acquired_conns", "Connections in use.", func() float64 { return float64(pool.Stat().AcquiredConns()) })
	gauge("db_pool_idle_conns", "Idle connections.", func() float64 { return float64(pool.Stat().IdleConns()) })
	gauge("db_pool_total_conns", "Total connections.", func() float64 { return float64(pool.Stat().TotalConns()) })
	gauge("db_pool_max_conns", "Pool size limit.", func() float64 { return float64(pool.Stat().MaxConns()) })
}

// RegisterQueueDepth exports the number of pending tasks per queue.
func (m *Metrics) RegisterQueueDepth(depth func() map[string]int) {
	m.Registry.MustRegister(&queueCollector{
		desc:  prometheus.NewDesc("queue_depth", "Pending tasks per queue.", []string{"queue"}, nil),
		depth: depth,
	})
}

type queueCollector struct {
	desc  *prometheus.Desc
	depth func() map[string]int
}

func (c *queueCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }
func (c *queueCollector) Collect(ch chan<- prometheus.Metric) {
	for q, n := range c.depth() {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(n), q)
	}
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
}
