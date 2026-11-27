package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"boilerplate/internal/shared/apperr"
	"boilerplate/internal/shared/reqctx"
)

func echo(_ context.Context, args json.RawMessage) (string, error) { return string(args), nil }

func TestRegisterValidates(t *testing.T) {
	r := NewRegistry()
	for _, name := range []string{"", "has space", "dot.name", "ёж", string(make([]byte, 65))} {
		if err := r.Register(Tool{Name: name, Handler: echo}); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	if err := r.Register(Tool{Name: "no_handler"}); err == nil {
		t.Error("tool without a handler accepted")
	}
	if err := r.Register(Tool{Name: "ok-1", Handler: echo}); err != nil {
		t.Fatal(err)
	}
	got, _ := r.Get("ok-1")
	if got.Source != SourceLocal || string(got.Schema) != string(emptySchema) || got.Timeout == 0 {
		t.Fatalf("defaults not applied: %+v", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("MustRegister must panic on an invalid tool")
		}
	}()
	r.MustRegister(Tool{Name: "bad name", Handler: echo})
}

func TestListAndCallRespectPermissions(t *testing.T) {
	r := NewRegistry()
	r.MustRegister(Tool{Name: "b_public", Handler: echo})
	r.MustRegister(Tool{Name: "a_items", Permission: "items:read", Handler: echo})
	r.MustRegister(Tool{Name: "c_admin", Permission: "mcp:execute", Handler: echo})
	user := reqctx.NewPrincipal(uuid.New(), "u@example.com", "items:read")
	ctx := context.Background()

	list := r.ListFor(user)
	if len(list) != 2 || list[0].Name != "a_items" || list[1].Name != "b_public" {
		t.Fatalf("want sorted, permitted tools only: %+v", list)
	}
	if out, err := r.Call(ctx, user, "a_items", json.RawMessage(`{"x":1}`)); err != nil || out != `{"x":1}` {
		t.Fatalf("%q %v", out, err)
	}
	if out, _ := r.Call(ctx, user, "b_public", nil); out != `{}` {
		t.Fatalf("missing arguments must become an empty object, got %q", out)
	}
	if _, err := r.Call(ctx, user, "c_admin", nil); !apperr.Is(err, "forbidden") {
		t.Fatalf("forbidden tool: %v", err)
	}
	if _, err := r.Call(ctx, user, "ghost", nil); !apperr.Is(err, "not_found") {
		t.Fatalf("unknown tool: %v", err)
	}
	if _, err := r.Call(ctx, user, "b_public", json.RawMessage(`{broken`)); !apperr.Is(err, "bad_request") {
		t.Fatalf("invalid JSON: %v", err)
	}
}

func TestCallTimeoutAndUnregisterPrefix(t *testing.T) {
	r := NewRegistry()
	r.MustRegister(Tool{Name: "slow", Timeout: 20 * time.Millisecond, Handler: func(ctx context.Context, _ json.RawMessage) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}})
	r.MustRegister(Tool{Name: "demo__a", Handler: echo})
	r.MustRegister(Tool{Name: "demo__b", Handler: echo})
	r.MustRegister(Tool{Name: "demo2__a", Handler: echo})
	p := reqctx.NewPrincipal(uuid.New(), "u@example.com")
	start := time.Now()
	if _, err := r.Call(context.Background(), p, "slow", nil); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("per-tool timeout not enforced: %v", err)
	}
	r.UnregisterPrefix("demo__")
	if _, ok := r.Get("demo__a"); ok {
		t.Fatal("prefix not removed")
	}
	if _, ok := r.Get("demo2__a"); !ok {
		t.Fatal("another server's tools were removed")
	}
}
