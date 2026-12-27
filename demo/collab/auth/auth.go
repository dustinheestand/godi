// Package auth provides an unscoped source.Ambient[domain.Caller] extracted
// from incoming request context, plus HTTP middleware that reads caller
// identity headers at the transport boundary.
package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/source"
)

const (
	HeaderCallerSubject = "X-Caller-Subject"
	HeaderCallerTeam    = "X-Caller-Team"
	HeaderCallerBot     = "X-Caller-Bot"
)

var ErrUnauthenticated = errors.New("auth: no caller attached to context")

type callerKey struct{}

// WithCaller attaches an authenticated Caller to ctx at the transport boundary.
func WithCaller(ctx context.Context, c domain.Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// HTTPMiddleware extracts caller headers from incoming HTTP requests and
// attaches a domain.Caller to the request context when X-Caller-Subject is
// present. Unauthenticated requests proceed without a caller on ctx so
// source.Ambient[domain.Caller] lazily returns ErrUnauthenticated when needed.
func HTTPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		subject := strings.TrimSpace(r.Header.Get(HeaderCallerSubject))
		if subject != "" {
			caller := domain.Caller{
				Subject: subject,
				Team:    strings.TrimSpace(r.Header.Get(HeaderCallerTeam)),
				IsBot:   strings.EqualFold(strings.TrimSpace(r.Header.Get(HeaderCallerBot)), "true"),
			}
			r = r.WithContext(WithCaller(r.Context(), caller))
		}
		next.ServeHTTP(w, r)
	})
}

// CallerFromContext extracts an authenticated Caller attached by WithCaller or
// HTTPMiddleware, returning ErrUnauthenticated when missing or empty.
func CallerFromContext(ctx context.Context) (domain.Caller, error) {
	c, ok := ctx.Value(callerKey{}).(domain.Caller)
	if !ok || c.Subject == "" {
		return domain.Caller{}, ErrUnauthenticated
	}
	return c, nil
}

type callerModule struct {
	fx.In
}

func (callerModule) produce(ctx context.Context) (domain.Caller, error) {
	return CallerFromContext(ctx)
}

// Module provides source.Ambient[domain.Caller].
func Module() fx.Option {
	return fx.Provide(func(m callerModule) source.Ambient[domain.Caller] {
		return m.produce
	})
}
