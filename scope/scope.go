// Package scope provides scoped singleflight memoization on context.Context
// for source.Source[S, T] data graphs.
//
// The package intentionally has no dependency on any DI framework; Scoped
// returns a plain Go constructor that plugs directly into fx.Provide (pairing
// cleanly with bare fx.In *Module structs and unexported produce methods).
package scope

import (
	"context"
	"reflect"
	"runtime"
	"strings"

	"github.com/dustinheestand/godi/source"
)

// Scope aliases source.Scope for convenience when referring to scopes in
// wiring code.
type Scope = source.Scope

// Scoped binds a configure-time module struct's unexported value-receiver
// produce method into a constructor returning a singleflight-memoized
// source.Source[S, T].
//
// Typical usage with a concrete scope and an fx.In module struct:
//
//	type authorTrustModule struct {
//	    fx.In
//	    Author   source.Source[RequestScope, domain.AuthorHandle]
//	    Registry *registry.Registry
//	}
//
//	func (m authorTrustModule) produce(ctx context.Context, s RequestScope) (domain.TrustLevel, error) { ... }
//
//	fx.Provide(scope.Scoped(authorTrustModule.produce))
func Scoped[M any, S Scope, T any](
	fn func(M, context.Context, S) (T, error),
	opts ...Option,
) func(M) source.Source[S, T] {
	defaultName := funcName(fn)
	return func(m M) source.Source[S, T] {
		cfg := applyOptions(defaultName, opts)
		raw := func(ctx context.Context, s S) (T, error) {
			return fn(m, ctx, s)
		}
		if cfg.uncached {
			return raw
		}
		return memoizeSource(raw, cfg)
	}
}

// Memoize wraps an existing source.Source[S, T] with singleflight memoization
// on the scope S cache attached to context.Context.
func Memoize[S Scope, T any](src source.Source[S, T], opts ...Option) source.Source[S, T] {
	cfg := applyOptions(funcName(src), opts)
	if cfg.uncached {
		return src
	}
	return memoizeSource(src, cfg)
}

func funcName(fn any) string {
	rv := reflect.ValueOf(fn)
	if !rv.IsValid() || rv.Kind() != reflect.Func {
		return "unknown"
	}
	pc := rv.Pointer()
	if pc == 0 {
		return "unknown"
	}
	f := runtime.FuncForPC(pc)
	if f == nil {
		return "unknown"
	}
	name := f.Name()
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	return name
}
