// Package reqctx carries per-request data (request id, client ip, principal) in context.
package reqctx

import (
	"context"

	"github.com/google/uuid"
)

type Meta struct {
	RequestID string
	IP        string
	UserAgent string
}

// Principal is the authenticated user with effective permissions.
type Principal struct {
	UserID uuid.UUID
	Email  string
	Perms  map[string]struct{}
}

func (p *Principal) Can(perm string) bool {
	if p == nil {
		return false
	}
	_, ok := p.Perms[perm]
	return ok
}

// CanAccess reports whether the principal may act on a resource owned by owner:
// either holds `perm` and owns it, or holds `perm:any`.
func (p *Principal) CanAccess(perm string, owner uuid.UUID) bool {
	if p == nil {
		return false
	}
	if p.Can(perm + ":any") {
		return true
	}
	return p.Can(perm) && p.UserID == owner
}

func (p *Principal) PermList() []string {
	out := make([]string, 0, len(p.Perms))
	for k := range p.Perms {
		out = append(out, k)
	}
	return out
}

type metaKey struct{}
type principalKey struct{}

func WithMeta(ctx context.Context, m Meta) context.Context {
	return context.WithValue(ctx, metaKey{}, m)
}

func MetaFrom(ctx context.Context) Meta {
	m, _ := ctx.Value(metaKey{}).(Meta)
	return m
}

func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func PrincipalFrom(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}

// NewPrincipal is a helper mostly for tests.
func NewPrincipal(id uuid.UUID, email string, perms ...string) *Principal {
	p := &Principal{UserID: id, Email: email, Perms: map[string]struct{}{}}
	for _, s := range perms {
		p.Perms[s] = struct{}{}
	}
	return p
}
