// Package authn carries the authenticated principal through the request context.
package authn

import (
	"context"

	"axerp/internal/platform/authz"
)

type Principal struct {
	UserID             int64
	TenantID           int64
	Username           string
	Name               string
	Initials           string
	RoleLabel          string
	RoleCodes          []string
	MustChangePassword bool
	Permissions        authz.Set
}

type ctxKey struct{}

func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok
}

// Can reports whether the current principal holds a permission.
func Can(ctx context.Context, key string) bool {
	p, ok := FromContext(ctx)
	if !ok {
		return false
	}
	return p.Permissions.Has(key)
}
