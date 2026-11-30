// Package fxscope provides Uber fx wiring helpers for polymorphic
// scope.Dispatch tables.
//
// Packages source, scope, and fakesource remain stdlib-only; import fxscope
// only in wiring code that uses go.uber.org/fx.
//
// Typical usage for a polymorphic scope interface whose simple concrete scopes
// satisfy a synchronous accessor interface while complex scopes derive the
// value lazily via an async module tree:
//
//	// Boundary wiring (once per polymorphic input):
//	fxscope.Dispatch[AuthorScope](SyncAuthorScope.AuthorHandle)
//
//	// Async concrete-scope module (registered from its own file):
//	fxscope.ProvideCase[AuthorScope](authorByEmailModule.produce, scope.WithName("authorByEmail"))
package fxscope

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

// caseGroupTag is the shared fx MultiBinder group tag used by Dispatch,
// DispatchOnly, and ProvideCase. Because Uber dig keys value groups by
// (groupName, elementType), distinct (Iface, T) pairs never collide even when
// sharing this single tag.
const caseGroupTag = `group:"godi_scope_cases"`

// Dispatch provides a source.Source[Iface, T] that routes each call lazily by
// concrete scope type:
//  1. If a case was registered for the concrete scope via ProvideCase[Iface],
//     that scoped source is invoked.
//  2. Otherwise, if the concrete scope implements Sync, syncFn(s) is returned.
//  3. Otherwise, an error wrapping scope.ErrUnhandledScope is returned.
//
// Sync and T are inferred from syncFn, allowing concise interface method
// expressions such as fxscope.Dispatch[AuthorScope](SyncAuthorScope.AuthorHandle).
//
// Misconfiguration (nil syncFn, non-interface Iface or Sync, Sync not
// implementing Iface, or duplicate cases) is reported via fx.Error / fx startup
// errors rather than panicking.
func Dispatch[Iface scope.Scope, Sync scope.Scope, T any](
	syncFn func(Sync) T,
) fx.Option {
	if syncFn == nil {
		return fx.Error(errors.New("fxscope.Dispatch: nil syncFn"))
	}
	it := reflect.TypeFor[Iface]()
	st := reflect.TypeFor[Sync]()
	if it.Kind() != reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.Dispatch: %s must be an interface scope type", it))
	}
	if st.Kind() != reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.Dispatch: %s must be an interface scope type", st))
	}
	if !st.Implements(it) {
		return fx.Error(fmt.Errorf("fxscope.Dispatch: %s does not implement %s", st, it))
	}
	return fx.Provide(
		fx.Annotate(
			func(cases []scope.Case[Iface, T]) (source.Source[Iface, T], error) {
				return scope.Dispatch(cases, func(_ context.Context, s Iface) (T, error) {
					if syncScope, ok := any(s).(Sync); ok {
						return syncFn(syncScope), nil
					}
					var zero T
					return zero, fmt.Errorf("%w: %T neither implements %s nor has a registered case",
						scope.ErrUnhandledScope, s, st)
				})
			},
			fx.ParamTags(caseGroupTag),
		),
	)
}

// DispatchOnly provides a source.Source[Iface, T] that routes strictly to cases
// registered via ProvideCase[Iface], returning an error wrapping
// scope.ErrUnhandledScope for any concrete scope without a registered case.
//
// Misconfiguration (non-interface Iface or duplicate cases) is reported via
// fx.Error / fx startup errors rather than panicking.
func DispatchOnly[Iface scope.Scope, T any]() fx.Option {
	it := reflect.TypeFor[Iface]()
	if it.Kind() != reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.DispatchOnly: %s must be an interface scope type", it))
	}
	return fx.Provide(
		fx.Annotate(
			func(cases []scope.Case[Iface, T]) (source.Source[Iface, T], error) {
				return scope.Dispatch(cases, nil)
			},
			fx.ParamTags(caseGroupTag),
		),
	)
}

// ProvideCase binds a concrete-scope module's produce method as a memoized
// source.Source[Concrete, T] (via scope.Scoped) and registers it into Iface's
// dispatch table (via scope.For).
//
// M, Concrete, and T are inferred from fn, so callers only specify [Iface]:
//
//	fxscope.ProvideCase[AuthorScope](authorByEmailModule.produce, scope.WithName("authorByEmail"))
//
// Misconfiguration (nil fn, non-interface Iface, or Concrete not being a
// concrete type implementing Iface) is reported via fx.Error rather than
// panicking.
func ProvideCase[Iface scope.Scope, M any, Concrete scope.Scope, T any](
	fn func(M, context.Context, Concrete) (T, error),
	opts ...scope.Option,
) fx.Option {
	if fn == nil {
		return fx.Error(errors.New("fxscope.ProvideCase: nil fn"))
	}
	it := reflect.TypeFor[Iface]()
	ct := reflect.TypeFor[Concrete]()
	if it.Kind() != reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.ProvideCase: %s must be an interface scope type", it))
	}
	if ct.Kind() == reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.ProvideCase: %s must be a concrete scope type, not an interface", ct))
	}
	if !ct.Implements(it) {
		return fx.Error(fmt.Errorf("fxscope.ProvideCase: concrete scope %s does not implement %s", ct, it))
	}
	return fx.Options(
		fx.Provide(scope.Scoped(fn, opts...)),
		fx.Provide(
			fx.Annotate(
				scope.For[Iface, Concrete, T],
				fx.ResultTags(caseGroupTag),
			),
		),
	)
}
