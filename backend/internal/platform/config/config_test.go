package config

import (
	"strings"
	"testing"
)

func set(t *testing.T, kv map[string]string) {
	t.Helper()
	// Start from a clean slate so the developer's shell does not leak in.
	for _, k := range []string{"APP_ENV", "DATABASE_URL", "REDIS_URL", "JWT_SECRET", "COOKIE_SAMESITE", "COOKIE_SECURE",
		"CORS_ORIGINS", "AI_PROVIDER", "AI_EMBED_PROVIDER", "AI_API_KEY", "TRUSTED_PROXIES", "RAG_CHUNK_SIZE",
		"RAG_CHUNK_OVERLAP", "DB_MAX_CONNS", "SEED_DEV_USERS", "ACCESS_TOKEN_TTL", "AUTO_MIGRATE"} {
		t.Setenv(k, "")
	}
	for k, v := range kv {
		t.Setenv(k, v)
	}
	t.Chdir(t.TempDir()) // no .env file here
}

func TestLocalDefaults(t *testing.T) {
	set(t, map[string]string{"DATABASE_URL": "postgres://x"})
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsLocal() || c.JWTSecret == "" || !c.AutoMigrate || !c.SeedDevUsers || c.CookieSecure {
		t.Fatalf("unexpected local defaults: %+v", c)
	}
	if c.AI.Provider != "mock" || c.AI.EmbedProvider != "mock" || c.Limits.BodyLimit != 1024<<10 {
		t.Fatalf("unexpected defaults: %+v %+v", c.AI, c.Limits)
	}
}

func TestProductionReportsEverythingMissing(t *testing.T) {
	set(t, map[string]string{"APP_ENV": "production"})
	_, err := Load()
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"DATABASE_URL is required", "JWT_SECRET is required", "REDIS_URL is required"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error must mention %q:\n%v", want, err)
		}
	}
}

func TestValidationMessages(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"JWT_SECRET": "short"}, "at least 32 characters"},
		{map[string]string{"COOKIE_SAMESITE": "none"}, "requires COOKIE_SECURE=true"},
		{map[string]string{"CORS_ORIGINS": "*"}, "'*' is not allowed"},
		{map[string]string{"AI_PROVIDER": "skynet"}, "AI_PROVIDER must be"},
		{map[string]string{"TRUSTED_PROXIES": "not-an-ip"}, "invalid CIDR"},
		{map[string]string{"RAG_CHUNK_SIZE": "100", "RAG_CHUNK_OVERLAP": "100"}, "RAG_CHUNK_OVERLAP must be smaller"},
		{map[string]string{"DB_MAX_CONNS": "many"}, "DB_MAX_CONNS must be a non-negative integer"},
		{map[string]string{"ACCESS_TOKEN_TTL": "soon"}, "must be a duration"},
		{map[string]string{"AUTO_MIGRATE": "maybe"}, "must be true or false"},
		{map[string]string{"APP_ENV": "staging"}, "APP_ENV must be"},
	}
	for _, c := range cases {
		c.env["DATABASE_URL"] = "postgres://x"
		set(t, c.env)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: want %q, got %v", c.env, c.want, err)
		}
	}
}

func TestEmbedProviderAndProxies(t *testing.T) {
	set(t, map[string]string{"DATABASE_URL": "postgres://x", "AI_PROVIDER": "anthropic", "AI_API_KEY": "sk-x",
		"TRUSTED_PROXIES": "10.0.0.1, 173.245.48.0/20, ::1"})
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.AI.EmbedProvider != "openai_compat" {
		t.Fatalf("anthropic + OpenAI key should embed via openai_compat, got %s", c.AI.EmbedProvider)
	}
	if len(c.TrustedProxies) != 3 {
		t.Fatalf("proxies = %v", c.TrustedProxies)
	}
	set(t, map[string]string{"DATABASE_URL": "postgres://x", "AI_PROVIDER": "anthropic"})
	c, _ = Load()
	if c.AI.EmbedProvider != "mock" {
		t.Fatalf("anthropic without an embeddings key falls back to mock, got %s", c.AI.EmbedProvider)
	}
}

func TestAssistantTimezoneIsFixedToYakutsk(t *testing.T) {
	set(t, map[string]string{"APP_ENV": "local", "DATABASE_URL": "postgres://localhost/app", "ASSISTANT_DEFAULT_TZ": "Europe/Moscow"})
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AssistantTZ != "Asia/Yakutsk" {
		t.Fatalf("demo timezone must be Yakutsk: %s", cfg.AssistantTZ)
	}
}
