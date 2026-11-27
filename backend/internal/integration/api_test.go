//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"boilerplate/internal/app"
	"boilerplate/internal/platform/config"
)

// client is a small API client with a cookie jar, like a browser.
type client struct {
	t     *testing.T
	base  string
	http  *http.Client
	token string
}

func newClient(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, http: &http.Client{Jar: jar}}
}

func (c *client) raw(method, path string, body any, headers map[string]string) (int, map[string]any) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+"/api/v1"+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	data, _ := io.ReadAll(res.Body)
	_ = json.Unmarshal(data, &out)
	if out == nil {
		out = map[string]any{"_raw": string(data)}
	}
	return res.StatusCode, out
}

func (c *client) do(method, path string, body any) (int, map[string]any) {
	return c.raw(method, path, body, nil)
}

func (c *client) must(method, path string, body any, want int) map[string]any {
	c.t.Helper()
	code, out := c.do(method, path, body)
	if code != want {
		c.t.Fatalf("%s %s: status %d, want %d: %v", method, path, code, want, out)
	}
	return out
}

func (c *client) errCode(method, path string, body any, wantStatus int) string {
	c.t.Helper()
	code, out := c.do(method, path, body)
	if code != wantStatus {
		c.t.Fatalf("%s %s: status %d, want %d: %v", method, path, code, wantStatus, out)
	}
	e, _ := out["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func (c *client) signIn(email, password string) {
	c.t.Helper()
	out := c.must("POST", "/auth/login", map[string]string{"email": email, "password": password}, 200)
	c.token = out["access_token"].(string)
}

func (c *client) register(email string) {
	c.t.Helper()
	out := c.must("POST", "/auth/register", map[string]string{"email": email, "password": "long-enough-1", "name": "T"}, 201)
	c.token = out["access_token"].(string)
}

func (c *client) refreshCookie() string {
	u, _ := url.Parse(c.base + "/api/v1/auth/refresh")
	for _, ck := range c.http.Jar.Cookies(u) {
		if ck.Name == "refresh_token" {
			return ck.Value
		}
	}
	return ""
}

func startApp(t *testing.T) *httptest.Server {
	t.Helper()
	t.Setenv("DATABASE_URL", pgURL)
	t.Setenv("REDIS_URL", redisURL)
	t.Setenv("APP_ENV", "local")
	t.Setenv("FILES_DIR", t.TempDir())
	t.Setenv("MCP_CONFIG", "")
	t.Setenv("RATE_LIMIT_AUTH_PER_MIN", "1000")
	t.Setenv("RATE_LIMIT_IP_PER_MIN", "100000")
	t.Setenv("RATE_LIMIT_USER_PER_MIN", "100000")
	t.Chdir(t.TempDir()) // no .env file
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	bctx, cancel := context.WithCancel(ctx)
	bg := a.RunBackground(bctx)
	workerDone := make(chan struct{})
	go func() { a.RunWorker(bctx); close(workerDone) }()
	srv := httptest.NewServer(a.Router())
	t.Cleanup(func() {
		srv.Close()
		cancel()
		<-workerDone
		bg.Wait()
		a.Close()
	})
	return srv
}

func TestAPIEndToEnd(t *testing.T) {
	srv := startApp(t)
	alice, bob, admin := newClient(t, srv.URL), newClient(t, srv.URL), newClient(t, srv.URL)
	aliceEmail := uniq("alice") + "@example.com"
	alice.register(aliceEmail)
	bob.register(uniq("bob") + "@example.com")
	admin.signIn("admin@local.dev", "admin12345") // created by the dev seed

	t.Run("registration gives the user role and permissions", func(t *testing.T) {
		me := alice.must("GET", "/me", nil, 200)
		if roles := me["roles"].([]any); len(roles) != 1 || roles[0] != "user" {
			t.Fatalf("%v", me)
		}
		perms := strings.Join(toStrings(me["permissions"]), ",")
		for _, p := range []string{"items:read", "items:write", "ai:use", "rag:read", "rag:ingest"} {
			if !strings.Contains(perms, p) {
				t.Fatalf("user is missing %s: %s", p, perms)
			}
		}
		if strings.Contains(perms, "users:manage") || strings.Contains(perms, "audit:read") {
			t.Fatalf("user has admin permissions: %s", perms)
		}
		if code, _ := newClient(t, srv.URL).do("GET", "/me", nil); code != 401 {
			t.Fatalf("anonymous /me: %d", code)
		}
	})

	t.Run("403 without permission, admin allowed", func(t *testing.T) {
		for _, path := range []string{"/users", "/audit", "/roles", "/mcp/servers"} {
			if code := alice.errCode("GET", path, nil, 403); code != "forbidden" {
				t.Fatalf("%s: %s", path, code)
			}
			admin.must("GET", path, nil, 200)
		}
	})

	var itemID string
	t.Run("items: owners are isolated", func(t *testing.T) {
		item := alice.must("POST", "/items", map[string]string{"title": "Alice's secret"}, 201)
		itemID = item["id"].(string)
		alice.must("GET", "/items/"+itemID, nil, 200)
		for _, m := range []string{"GET", "PATCH", "DELETE"} {
			if code := bob.errCode(m, "/items/"+itemID, map[string]string{"title": "pwned"}, 404); code != "not_found" {
				t.Fatalf("%s: %s", m, code)
			}
		}
		if list := bob.must("GET", "/items", nil, 200); list["meta"].(map[string]any)["total"] != 0.0 {
			t.Fatalf("bob sees alice's items: %v", list)
		}
		if code := bob.errCode("GET", "/items?scope=all", nil, 403); code != "forbidden" {
			t.Fatalf("scope=all needs items:read:any: %s", code)
		}
		alice.must("PATCH", "/items/"+itemID, map[string]string{"status": "done"}, 200)
		alice.errCode("POST", "/items", map[string]string{"title": ""}, 422)
	})

	t.Run("refresh rotates the token; replay revokes the session", func(t *testing.T) {
		old := alice.refreshCookie()
		if old == "" {
			t.Fatal("no refresh cookie")
		}
		out := alice.must("POST", "/auth/refresh", nil, 200)
		alice.token = out["access_token"].(string)
		if alice.refreshCookie() == old {
			t.Fatal("refresh token was not rotated")
		}
		replay := map[string]string{"Cookie": "refresh_token=" + old}
		// A second tab racing within the grace period is a conflict, not theft.
		fresh := newClient(t, srv.URL)
		if code, out := fresh.raw("POST", "/auth/refresh", nil, replay); code != 409 {
			t.Fatalf("immediate replay: %d %v", code, out)
		}
		// Replaying later means the token leaked: the whole session dies.
		if _, err := pool.Exec(ctx, `UPDATE refresh_tokens SET used_at = now() - interval '1 minute' WHERE token_hash = encode(sha256($1::bytea), 'hex')`, old); err != nil {
			t.Fatal(err)
		}
		code, body := fresh.raw("POST", "/auth/refresh", nil, replay)
		if code != 401 || body["error"].(map[string]any)["code"] != "refresh_reused" {
			t.Fatalf("reuse must be detected: %d %v", code, body)
		}
		if code, _ := newClient(t, srv.URL).raw("POST", "/auth/refresh", nil, map[string]string{"Cookie": "refresh_token=" + alice.refreshCookie()}); code != 401 {
			t.Fatalf("the newest token of the revoked session must be dead too: %d", code)
		}
		alice.signIn(aliceEmail, "long-enough-1") // a fresh login still works
	})

	t.Run("changing the role matrix takes effect immediately", func(t *testing.T) {
		roles := admin.must("GET", "/roles", nil, 200)["items"].([]any)
		var userRole map[string]any
		for _, r := range roles {
			if r.(map[string]any)["name"] == "user" {
				userRole = r.(map[string]any)
			}
		}
		id := userRole["id"].(string)
		original := toStrings(userRole["permissions"])
		t.Cleanup(func() { admin.must("PUT", "/roles/"+id+"/permissions", map[string]any{"permissions": original}, 200) })

		alice.must("GET", "/items", nil, 200) // warms the permission caches (local + Redis)
		var without []string
		for _, p := range original {
			if p != "items:read" {
				without = append(without, p)
			}
		}
		admin.must("PUT", "/roles/"+id+"/permissions", map[string]any{"permissions": without}, 200)
		if code := alice.errCode("GET", "/items", nil, 403); code != "forbidden" {
			t.Fatalf("revoked permission must apply on the next request: %s", code)
		}
		admin.must("PUT", "/roles/"+id+"/permissions", map[string]any{"permissions": original}, 200)
		alice.must("GET", "/items", nil, 200)
	})

	t.Run("audit trail", func(t *testing.T) {
		// Audit is written asynchronously, so wait for every expected event.
		wanted := []string{"auth.register", "auth.login", "auth.refresh", "items.create", "items.update", "auth.refresh_reuse"}
		var actions string
		eventually(t, "audit events written by the worker ("+strings.Join(wanted, ", ")+")", func() bool {
			out := alice.must("GET", "/me/audit?per_page=50", nil, 200)
			var list []string
			for _, e := range out["items"].([]any) {
				list = append(list, e.(map[string]any)["action"].(string))
			}
			actions = strings.Join(list, ",")
			for _, want := range wanted {
				if !strings.Contains(actions, want) {
					return false
				}
			}
			return true
		})
		_ = actions
		out := admin.must("GET", "/audit?action=roles.&result=success", nil, 200)
		if out["meta"].(map[string]any)["total"].(float64) < 2 {
			t.Fatalf("role changes must be audited: %v", out)
		}
		if strings.Contains(toJSON(out), "long-enough-1") {
			t.Fatal("a password leaked into the audit log")
		}
	})

	t.Run("background job and AI", func(t *testing.T) {
		job := alice.must("POST", "/jobs/demo", map[string]int{"steps": 2, "step_ms": 20}, 202)
		eventually(t, "job to succeed", func() bool {
			return alice.must("GET", "/jobs/"+job["id"].(string), nil, 200)["status"] == "succeeded"
		})
		if code := bob.errCode("GET", "/jobs/"+job["id"].(string), nil, 404); code != "not_found" {
			t.Fatal(code)
		}
		chat := alice.must("POST", "/ai/chat", map[string]any{"messages": []map[string]string{{"role": "user", "content": "hi"}}}, 200)
		if chat["message"].(map[string]any)["content"] != "Mock answer to: hi" {
			t.Fatalf("%v", chat)
		}
		if usage := alice.must("GET", "/ai/usage", nil, 200); usage["requests_today"].(float64) < 1 {
			t.Fatalf("usage must be recorded in Postgres: %v", usage)
		}
	})

	t.Run("health reports every dependency", func(t *testing.T) {
		res, err := http.Get(srv.URL + "/readyz")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body struct {
			Status string
			Checks map[string]struct{ Status string }
		}
		_ = json.NewDecoder(res.Body).Decode(&body)
		for _, name := range []string{"postgres", "redis", "queue", "ai", "mcp"} {
			if body.Checks[name].Status != "ok" {
				t.Fatalf("%s: %+v", name, body)
			}
		}
	})
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
