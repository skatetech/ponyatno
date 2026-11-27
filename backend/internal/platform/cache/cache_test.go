package cache

import (
	"context"
	"testing"
	"time"

	"boilerplate/internal/platform/redisx"
)

func TestMemoryTTL(t *testing.T) {
	now := time.Now()
	m := NewMemory()
	m.now = func() time.Time { return now }
	ctx := context.Background()
	m.Set(ctx, "a", []byte("1"), time.Second)
	m.Set(ctx, "b", []byte("2"), 0)
	if v, ok := m.Get(ctx, "a"); !ok || string(v) != "1" {
		t.Fatal("expected hit")
	}
	now = now.Add(2 * time.Second)
	if _, ok := m.Get(ctx, "a"); ok {
		t.Fatal("expected expiry")
	}
	if _, ok := m.Get(ctx, "b"); !ok {
		t.Fatal("zero ttl means no expiry")
	}
	m.Delete(ctx, "b")
	if _, ok := m.Get(ctx, "b"); ok {
		t.Fatal("expected delete")
	}
	m.Set(ctx, "c", []byte("3"), 0)
	m.Clear()
	if _, ok := m.Get(ctx, "c"); ok {
		t.Fatal("expected clear")
	}
}

func TestRedisCacheFailsOpenWithoutRedis(t *testing.T) {
	rc, err := redisx.New("") // not configured
	if err != nil {
		t.Fatal(err)
	}
	c := NewRedis(rc)
	ctx := context.Background()
	c.Set(ctx, "a", []byte("1"), time.Minute) // must not panic
	if _, ok := c.Get(ctx, "a"); ok {
		t.Fatal("cache without Redis must miss")
	}
	c.Delete(ctx, "a")
}

func TestFallbackPicksBackend(t *testing.T) {
	up := false
	primary, local := NewMemory(), NewMemory()
	f := &Fallback{Up: func() bool { return up }, Primary: primary, Local: local}
	ctx := context.Background()
	f.Set(ctx, "k", []byte("local"), 0)
	if _, ok := primary.Get(ctx, "k"); ok {
		t.Fatal("must write to local while primary is down")
	}
	up = true
	f.Set(ctx, "k", []byte("primary"), 0)
	if v, _ := f.Get(ctx, "k"); string(v) != "primary" {
		t.Fatalf("got %s", v)
	}
	f.Delete(ctx, "k")
	if _, ok := local.Get(ctx, "k"); ok {
		t.Fatal("delete must clear both backends")
	}
}
