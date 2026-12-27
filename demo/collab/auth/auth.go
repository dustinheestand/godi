// Package auth provides an unscoped source.Ambient[domain.Caller] extracted
// from incoming request context (mirroring gRPC/HTTP auth interceptor metadata).
package auth

import (
	"context"
	"errors"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi-demo/domain"
	"github.com/dustinheestand/godi/source"
)

var ErrUnauthenticated = errors.New("auth: no caller attached to context")

type callerKey struct{}

// WithCaller attaches an authenticated Caller to ctx at the transport boundary.
func WithCaller(ctx context.Context, c domain.Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

type callerModule struct {
	fx.In
}

func (callerModule) produce(ctx context.Context) (domain.Caller, error) {
	c, ok := ctx.Value(callerKey{}).(domain.Caller)
	if !ok || c.Subject == "" {
		return domain.Caller{}, ErrUnauthenticated
	}
	return c, nil
}

// Module provides source.Ambient[domain.Caller].
func Module() fx.Option {
	return fx.Provide(func(m callerModule) source.Ambient[domain.Caller] {
		return m.produce
	})
}
