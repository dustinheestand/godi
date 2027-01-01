// Package scope provides scoped singleflight memoization on context.Context
// for source.Source[S, T] data graphs.
//
// Each bound source allocates a unique pointer key inside its closure, so
// multiple nodes producing the same Go type (such as MultiBinder plugin
// groups) never collide. Caches are keyed on context.Context by the concrete
// runtime type of the scope value: entering a concrete request scope once via
// Enter(ctx, s) automatically serves all sources defined over any polymorphic
// scope interface it implements, while entering a nested child scope via
// Enter(ctx, child) gives the child an isolated cache.
//
// For polymorphic scope interfaces where some concrete scopes require a lazy
// async tree of modules to derive a boundary input, see For and Dispatch.
//
// Singleflight cancellation semantics:
//   - Concurrent callers of the same memoized source within the same scope
//     coalesce onto a single in-flight computation.
//   - A caller whose local context cancels or times out stops waiting
//     immediately and receives its context error, without aborting the shared
//     computation for remaining healthy waiters.
//   - If all active waiters cancel—or the root context passed to Enter
//     cancels—the in-flight computation is cancelled and evicted so future
//     calls may retry.
//   - By default, domain errors are cached for the lifetime of the scope while
//     context.Canceled and context.DeadlineExceeded are evicted for retry (see
//     WithErrorCachePolicy). Panics are caught, evicted, and re-panicked in
//     waiters so concurrent callers never deadlock.
//
// This package uses only the Go standard library and has no dependency on any
// DI framework; Scoped returns a plain constructor compatible with fx.Provide.
package scope

import (
	"context"
	"reflect"
	"runtime"
	"strings"

	"github.com/dustinheestand/godi/source"
)

// Scope aliases source.Scope for convenience in wiring code.
type Scope = source.Scope

// ScopeMarker aliases source.ScopeMarker for convenience alongside Scope.
type ScopeMarker = source.ScopeMarker

// Scoped binds a configure-time *Module struct's unexported value-receiver
// produce method into a constructor returning a singleflight-memoized
// source.Source[S, T].
//
// Each invocation of the returned constructor allocates a distinct cache key
// for the resulting source. Typical usage with a concrete scope and fx.In:
//
//	type authorTrustModule struct {
//	    fx.In
//	    Author   source.Source[RequestScope, AuthorHandle]
//	    Registry *registry.Registry
//	}
//
//	func (m authorTrustModule) produce(ctx context.Context, s RequestScope) (TrustLevel, error) { ... }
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
// on the scope cache attached to context.Context via Enter(ctx, s).
//
// Each call to Memoize allocates a unique cache key in its closure. Invoking
// the returned source on a context where Enter was not called for s's concrete
// type returns an error wrapping ErrScopeNotEntered.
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
