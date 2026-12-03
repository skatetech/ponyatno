// Package config loads and validates all configuration from environment variables.
package config

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// AssistantTimezone is fixed for the current Yakutsk demo.
const AssistantTimezone = "Asia/Yakutsk"

type Config struct {
	Env      string // local | production
	HTTPAddr string
	LogLevel string

	DatabaseURL    string
	DBMaxConns     int
	DBQueryTimeout time.Duration
	AutoMigrate    bool
	SeedDevUsers   bool

	RedisURL string

	JWTSecret           string
	AccessTTL           time.Duration
	RefreshTTL          time.Duration
	CookieSecure        bool
	CookieSameSite      string // lax | strict | none
	CookieDomain        string
	RegistrationEnabled bool

	CORSOrigins    []string
	TrustedProxies []*net.IPNet

	WorkerEmbedded    bool
	WorkerConcurrency int

	AI               AIConfig
	RAG              RAGConfig
	Langfuse         LangfuseConfig
	Telegram         TelegramConfig
	Google           GoogleConfig
	STT              STTConfig
	TokenEncKey      string  // hex-encoded 32-byte AES key for OAuth refresh tokens
	AssistantTZ      string  // fixed demo IANA timezone for alarms/time parsing
	AdminTelegramIDs []int64 // Telegram ids granted the admin role on login
	MCPConfigPath    string
	// AgentConfigPath points at agent.json (prompt, tools policy, limits);
	// empty means built-in defaults.
	AgentConfigPath string

	FilesDir     string
	FilesMaxSize int64

	Limits LimitsConfig
}

type AIConfig struct {
	Provider      string // mock | openai_compat | anthropic
	BaseURL       string
	APIKey        string
	Model         string
	EmbedProvider string // mock | openai_compat
	EmbedBaseURL  string
	EmbedAPIKey   string
	EmbedModel    string
	// RouteOrder / RouteAllowFallbacks fill the "provider" object of
	// OpenAI-compatible aggregators such as RouterAI.
	RouteOrder          []string
	RouteAllowFallbacks bool
	AnthropicAPIKey     string
	AnthropicModel      string
	AnthropicBaseURL    string
	Timeout             time.Duration
	MaxConcurrent       int
	MaxRetries          int
	DailyTokenLimit     int64
	MaxToolIters        int
	MaxTokens           int
	CacheTTL            time.Duration // 0 disables response cache
	PriceInPerMTok      float64
	PriceOutPerMTok     float64
}

type RAGConfig struct {
	Enabled      bool
	ChunkSize    int
	ChunkOverlap int
	TopK         int
}

// LangfuseConfig enables LLM observability export. Empty keys disable export
// (the local trace store still records every call).
type LangfuseConfig struct {
	Host      string
	PublicKey string
	SecretKey string
}

func (c LangfuseConfig) Enabled() bool { return c.Host != "" && c.PublicKey != "" && c.SecretKey != "" }

// TelegramConfig wires the bot transport. Empty token disables the bot while
// the rest of the API stays up.
type TelegramConfig struct {
	Token         string
	BotUsername   string
	WebURL        string // SPA base URL sent in /start for account linking
	PollerEnabled bool
	Proxy         string // optional http/socks5 proxy URL to reach api.telegram.org
}

func (c TelegramConfig) Enabled() bool { return c.Token != "" && c.PollerEnabled }

// GoogleConfig holds OAuth credentials and the two calendar ids.
type GoogleConfig struct {
	ClientID         string
	ClientSecret     string
	RedirectURL      string
	WorkCalendarID   string
	FamilyCalendarID string
}

func (c GoogleConfig) Enabled() bool { return c.ClientID != "" && c.ClientSecret != "" }

// STTConfig selects the speech-to-text provider for voice messages.
type STTConfig struct {
	Provider       string // off | routerai | yandex
	BaseURL        string
	APIKey         string
	Model          string
	YandexAPIKey   string
	YandexFolderID string
	MaxBytes       int64
}

func (c STTConfig) Enabled() bool { return c.Provider != "" && c.Provider != "off" }

type LimitsConfig struct {
	GlobalIPPerMin int
	UserPerMin     int
	AuthPerMin     int
	AIPerMin       int
	UploadPerMin   int
	MaxInFlight    int
	MaxSSEPerUser  int
	RequestTimeout time.Duration
	BodyLimit      int64
}

func (c *Config) IsLocal() bool { return c.Env != "production" }

const devJWTSecret = "dev-secret-change-me-dev-secret-change-me"

// Load reads .env (if present) and the process environment, then validates.
// All problems are reported at once so the operator can fix them in one pass.
func Load() (*Config, error) {
	_ = godotenv.Load() // optional; real env always wins
	var errs []string
	fail := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }

	c := &Config{
		Env:      str("APP_ENV", "local"),
		HTTPAddr: str("HTTP_ADDR", ":8080"),
		LogLevel: str("LOG_LEVEL", "info"),

		DatabaseURL:    str("DATABASE_URL", ""),
		DBMaxConns:     integer("DB_MAX_CONNS", 20, fail),
		DBQueryTimeout: duration("DB_QUERY_TIMEOUT", 5*time.Second, fail),
		RedisURL:       str("REDIS_URL", ""),

		JWTSecret:           str("JWT_SECRET", ""),
		AccessTTL:           duration("ACCESS_TOKEN_TTL", 15*time.Minute, fail),
		RefreshTTL:          duration("REFRESH_TOKEN_TTL", 30*24*time.Hour, fail),
		CookieSameSite:      strings.ToLower(str("COOKIE_SAMESITE", "lax")),
		CookieDomain:        str("COOKIE_DOMAIN", ""),
		RegistrationEnabled: boolean("AUTH_REGISTRATION_ENABLED", true, fail),

		CORSOrigins: list("CORS_ORIGINS", "http://localhost:5173"),

		WorkerConcurrency: integer("WORKER_CONCURRENCY", 10, fail),
		MCPConfigPath:     str("MCP_CONFIG", ""),
		AgentConfigPath:   str("AGENT_CONFIG", ""),
		FilesDir:          str("FILES_DIR", "./data/uploads"),
		FilesMaxSize:      int64(integer("FILES_MAX_SIZE_MB", 10, fail)) << 20,

		AI: AIConfig{
			Provider:            str("AI_PROVIDER", "mock"),
			BaseURL:             str("AI_BASE_URL", "https://api.openai.com/v1"),
			APIKey:              str("AI_API_KEY", ""),
			Model:               str("AI_MODEL", "gpt-4o-mini"),
			EmbedProvider:       str("AI_EMBED_PROVIDER", ""),
			EmbedBaseURL:        str("AI_EMBED_BASE_URL", ""),
			EmbedAPIKey:         str("AI_EMBED_API_KEY", ""),
			EmbedModel:          str("AI_EMBED_MODEL", "text-embedding-3-small"),
			RouteOrder:          list("AI_ROUTE_ORDER", ""),
			RouteAllowFallbacks: boolean("AI_ROUTE_ALLOW_FALLBACKS", true, fail),
			AnthropicAPIKey:     str("ANTHROPIC_API_KEY", ""),
			AnthropicModel:      str("ANTHROPIC_MODEL", "claude-opus-5-5"),
			AnthropicBaseURL:    str("ANTHROPIC_BASE_URL", ""),
			Timeout:             duration("AI_TIMEOUT", 60*time.Second, fail),
			MaxConcurrent:       integer("AI_MAX_CONCURRENT", 8, fail),
			MaxRetries:          integer("AI_MAX_RETRIES", 2, fail),
			DailyTokenLimit:     int64(integer("AI_DAILY_TOKEN_LIMIT", 200000, fail)),
			MaxToolIters:        integer("AI_MAX_TOOL_ITERATIONS", 5, fail),
			MaxTokens:           integer("AI_MAX_TOKENS", 1024, fail),
			CacheTTL:            duration("AI_CACHE_TTL", 0, fail),
			PriceInPerMTok:      float("AI_PRICE_INPUT_PER_MTOK", 0, fail),
			PriceOutPerMTok:     float("AI_PRICE_OUTPUT_PER_MTOK", 0, fail),
		},
		RAG: RAGConfig{
			Enabled:      boolean("RAG_ENABLED", true, fail),
			ChunkSize:    integer("RAG_CHUNK_SIZE", 800, fail),
			ChunkOverlap: integer("RAG_CHUNK_OVERLAP", 100, fail),
			TopK:         integer("RAG_TOP_K", 4, fail),
		},
		Langfuse: LangfuseConfig{
			Host:      str("LANGFUSE_HOST", ""),
			PublicKey: str("LANGFUSE_PUBLIC_KEY", ""),
			SecretKey: str("LANGFUSE_SECRET_KEY", ""),
		},
		Telegram: TelegramConfig{
			Token:         str("TELEGRAM_BOT_TOKEN", ""),
			BotUsername:   str("TELEGRAM_BOT_USERNAME", ""),
			WebURL:        str("ASSISTANT_WEB_URL", "http://localhost:5173"),
			PollerEnabled: boolean("TELEGRAM_POLLER_ENABLED", true, fail),
			Proxy:         str("TELEGRAM_PROXY", ""),
		},
		Google: GoogleConfig{
			ClientID:         str("GOOGLE_CLIENT_ID", ""),
			ClientSecret:     str("GOOGLE_CLIENT_SECRET", ""),
			RedirectURL:      str("GOOGLE_REDIRECT_URL", "http://localhost:8080/api/v1/assistant/google/callback"),
			WorkCalendarID:   str("GOOGLE_WORK_CALENDAR_ID", ""),
			FamilyCalendarID: str("GOOGLE_FAMILY_CALENDAR_ID", ""),
		},
		STT: STTConfig{
			Provider:       str("STT_PROVIDER", "off"),
			BaseURL:        str("STT_BASE_URL", "https://routerai.ru/api/v1"),
			APIKey:         str("STT_API_KEY", ""),
			Model:          str("STT_MODEL", "openai/whisper-large-v3-turbo"),
			YandexAPIKey:   str("STT_YANDEX_API_KEY", ""),
			YandexFolderID: str("STT_YANDEX_FOLDER_ID", ""),
			MaxBytes:       int64(integer("STT_MAX_MB", 20, fail)) << 20,
		},
		TokenEncKey: str("TOKEN_ENC_KEY", ""),
		AssistantTZ: AssistantTimezone,
		Limits: LimitsConfig{
			GlobalIPPerMin: integer("RATE_LIMIT_IP_PER_MIN", 300, fail),
			UserPerMin:     integer("RATE_LIMIT_USER_PER_MIN", 240, fail),
			AuthPerMin:     integer("RATE_LIMIT_AUTH_PER_MIN", 10, fail),
			AIPerMin:       integer("RATE_LIMIT_AI_PER_MIN", 30, fail),
			UploadPerMin:   integer("RATE_LIMIT_UPLOAD_PER_MIN", 10, fail),
			MaxInFlight:    integer("MAX_IN_FLIGHT", 256, fail),
			MaxSSEPerUser:  integer("MAX_SSE_PER_USER", 3, fail),
			RequestTimeout: duration("REQUEST_TIMEOUT", 15*time.Second, fail),
			BodyLimit:      int64(integer("BODY_LIMIT_KB", 1024, fail)) << 10,
		},
	}
	local := c.IsLocal()
	c.AutoMigrate = boolean("AUTO_MIGRATE", local, fail)
	c.SeedDevUsers = boolean("SEED_DEV_USERS", local, fail)
	c.WorkerEmbedded = boolean("WORKER_EMBEDDED", false, fail)
	c.CookieSecure = boolean("COOKIE_SECURE", !local, fail)
	for _, s := range list("ADMIN_TELEGRAM_IDS", "") {
		if id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			c.AdminTelegramIDs = append(c.AdminTelegramIDs, id)
		} else {
			fail("ADMIN_TELEGRAM_IDS must be comma-separated integers, got %q", s)
		}
	}

	if c.Env != "local" && c.Env != "production" {
		fail("APP_ENV must be 'local' or 'production', got %q", c.Env)
	}
	if c.DatabaseURL == "" {
		fail("DATABASE_URL is required, e.g. postgres://app:app@localhost:5432/app?sslmode=disable")
	}
	if c.JWTSecret == "" {
		if local {
			c.JWTSecret = devJWTSecret
		} else {
			fail("JWT_SECRET is required in production (use `openssl rand -hex 32`)")
		}
	} else if len(c.JWTSecret) < 32 {
		fail("JWT_SECRET must be at least 32 characters")
	}
	if !local {
		if c.JWTSecret == devJWTSecret {
			fail("JWT_SECRET must not be the development default in production")
		}
		if c.RedisURL == "" {
			fail("REDIS_URL is required in production")
		}
		if c.SeedDevUsers {
			fail("SEED_DEV_USERS must be false in production")
		}
	}
	switch c.CookieSameSite {
	case "lax", "strict":
	case "none":
		if !c.CookieSecure {
			fail("COOKIE_SAMESITE=none requires COOKIE_SECURE=true")
		}
	default:
		fail("COOKIE_SAMESITE must be lax, strict or none")
	}
	for _, o := range c.CORSOrigins {
		if o == "*" {
			fail("CORS_ORIGINS must list exact origins; '*' is not allowed with credentials")
		}
	}
	switch c.AI.Provider {
	case "mock", "openai_compat", "anthropic":
	default:
		fail("AI_PROVIDER must be mock, openai_compat or anthropic, got %q", c.AI.Provider)
	}
	if c.AI.EmbedProvider == "" {
		// Anthropic has no embeddings API: fall back to the OpenAI-compatible
		// endpoint when it is configured, otherwise to the mock embedder.
		switch {
		case c.AI.Provider == "openai_compat":
			c.AI.EmbedProvider = "openai_compat"
		case c.AI.Provider == "anthropic" && (c.AI.EmbedAPIKey != "" || c.AI.APIKey != ""):
			c.AI.EmbedProvider = "openai_compat"
		default:
			c.AI.EmbedProvider = "mock"
		}
	}
	if c.AI.EmbedProvider != "mock" && c.AI.EmbedProvider != "openai_compat" {
		fail("AI_EMBED_PROVIDER must be mock or openai_compat, got %q", c.AI.EmbedProvider)
	}
	if c.AI.EmbedBaseURL == "" {
		c.AI.EmbedBaseURL = c.AI.BaseURL
	}
	if c.AI.EmbedAPIKey == "" {
		c.AI.EmbedAPIKey = c.AI.APIKey
	}
	if c.RAG.ChunkOverlap >= c.RAG.ChunkSize {
		fail("RAG_CHUNK_OVERLAP must be smaller than RAG_CHUNK_SIZE")
	}
	switch c.STT.Provider {
	case "off", "routerai", "yandex":
	default:
		fail("STT_PROVIDER must be off, routerai or yandex, got %q", c.STT.Provider)
	}
	if c.TokenEncKey != "" {
		if b, err := hex.DecodeString(c.TokenEncKey); err != nil || len(b) != 32 {
			fail("TOKEN_ENC_KEY must be 64 hex characters (32 bytes), e.g. `openssl rand -hex 32`")
		}
	}
	for _, s := range list("TRUSTED_PROXIES", "") {
		if !strings.Contains(s, "/") {
			if strings.Contains(s, ":") {
				s += "/128"
			} else {
				s += "/32"
			}
		}
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			fail("TRUSTED_PROXIES: invalid CIDR %q", s)
			continue
		}
		c.TrustedProxies = append(c.TrustedProxies, n)
	}

	if len(errs) > 0 {
		return nil, errors.New("invalid configuration:\n  - " + strings.Join(errs, "\n  - "))
	}
	return c, nil
}

func str(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func integer(key string, def int, fail func(string, ...any)) int {
	v := str(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		fail("%s must be a non-negative integer, got %q", key, v)
		return def
	}
	return n
}

func float(key string, def float64, fail func(string, ...any)) float64 {
	v := str(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n < 0 {
		fail("%s must be a non-negative number, got %q", key, v)
		return def
	}
	return n
}

func boolean(key string, def bool, fail func(string, ...any)) bool {
	v := str(key, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		fail("%s must be true or false, got %q", key, v)
		return def
	}
	return b
}

func duration(key string, def time.Duration, fail func(string, ...any)) time.Duration {
	v := str(key, "")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		fail("%s must be a duration like 15m or 30s, got %q", key, v)
		return def
	}
	return d
}

func list(key, def string) []string {
	var out []string
	for _, s := range strings.Split(str(key, def), ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
