// Package fxscope provides Uber fx wiring helpers for scoped source.Source
// graphs and polymorphic scope.Dispatch tables.
//
// Packages source, scope, and fakesource remain stdlib-only; import fxscope
// only in wiring code that uses go.uber.org/fx.
//
// Typical usage combines declarative boundary/transform helpers (From, Map,
// MapPure, MapCase) with full fx.In modules (ProvideCase, scope.Scoped) and
// polymorphic dispatch tables (Dispatch, DispatchOnly):
//
//	// Boundary wiring (once per polymorphic input):
//	fxscope.DispatchOnly[AuthorScope, AuthorHandle]()
//
//	// Pure boundary extraction and field projections (zero fx.In structs):
//	fxscope.From(decodePayload, scope.WithName("payload"))
//	fxscope.MapCase[AuthorScope, DryRunScope](parseAuthor, scope.WithName("dryRunAuthor"))
//	fxscope.MapPure[AuthorScope](deriveTrustLevel, scope.WithName("authorTrust"))
//
//	// Multi-dependency / async concrete-scope module:
//	fxscope.ProvideCase[AuthorScope](commitAuthorModule.produce, scope.WithName("commitAuthor"))
package fxscope

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

// caseGroupTag is the shared fx MultiBinder group tag used by Dispatch,
// DispatchOnly, ProvideCase, and MapCase. Because Uber dig keys value groups by
// (groupName, elementType), distinct (Iface, T) pairs never collide even when
// sharing this single tag.
const caseGroupTag = `group:"godi_scope_cases"`

// Dispatch provides a source.Source[Iface, T] that routes each call lazily by
// concrete scope type:
//  1. If a case was registered for the concrete scope via ProvideCase[Iface] or
//     MapCase[Iface, Concrete], that scoped source is invoked.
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
// registered via ProvideCase[Iface] or MapCase[Iface, Concrete], returning an
// error wrapping scope.ErrUnhandledScope for any concrete scope without a
// registered case.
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
//	fxscope.ProvideCase[AuthorScope](commitAuthorModule.produce, scope.WithName("commitAuthor"))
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
	if err := validateCaseTypes[Iface, Concrete]("fxscope.ProvideCase"); err != nil {
		return fx.Error(err)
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

// From provides a memoized source.Source[S, T] that extracts or decodes T
// directly from scope S via fn, with zero DI dependencies and no fx.In struct.
//
// Both S and T are inferred from fn:
//
//	fxscope.From(extractWebhookTicket, scope.WithName("commitPromoteTicket"))
func From[S scope.Scope, T any](
	fn func(S) (T, error),
	opts ...scope.Option,
) fx.Option {
	if fn == nil {
		return fx.Error(errors.New("fxscope.From: nil fn"))
	}
	allOpts := withDefaultName(fn, opts)
	return fx.Provide(func() source.Source[S, T] {
		return scope.Memoize(func(_ context.Context, s S) (T, error) {
			return fn(s)
		}, allOpts...)
	})
}

// Map lifts a fallible pure transform fn (In -> (Out, error)) into a memoized
// source.Source[S, Out] that reads source.Source[S, In] from DI and propagates
// upstream errors automatically.
//
// In and Out are inferred from fn, so callers only specify [S]:
//
//	fxscope.Map[CommitPromoteScope](extractWebhookSHA, scope.WithName("commitPromoteSHA"))
func Map[S scope.Scope, In, Out any](
	fn func(In) (Out, error),
	opts ...scope.Option,
) fx.Option {
	if fn == nil {
		return fx.Error(errors.New("fxscope.Map: nil fn"))
	}
	allOpts := withDefaultName(fn, opts)
	return fx.Provide(func(in source.Source[S, In]) source.Source[S, Out] {
		return scope.Memoize(func(ctx context.Context, s S) (Out, error) {
			v, err := in(ctx, s)
			if err != nil {
				var zero Out
				return zero, err
			}
			return fn(v)
		}, allOpts...)
	})
}

// MapPure lifts an infallible pure transform fn (In -> Out) into a memoized
// source.Source[S, Out] that reads source.Source[S, In] from DI and propagates
// upstream errors automatically.
//
// In and Out are inferred from fn, so callers only specify [S]:
//
//	fxscope.MapPure[AuthorScope](deriveTrustLevel, scope.WithName("authorTrust"))
func MapPure[S scope.Scope, In, Out any](
	fn func(In) Out,
	opts ...scope.Option,
) fx.Option {
	if fn == nil {
		return fx.Error(errors.New("fxscope.MapPure: nil fn"))
	}
	return Map[S](func(in In) (Out, error) {
		return fn(in), nil
	}, withDefaultName(fn, opts)...)
}

// MapCase lifts a fallible pure transform fn (In -> (Out, error)) on concrete
// scope Concrete into a memoized source.Source[Concrete, Out] and registers it
// into polymorphic scope interface Iface's dispatch table.
//
// In and Out are inferred from fn:
//
//	fxscope.MapCase[GateScope, CommitPromoteScope](parseWebhookEnv, scope.WithName("commitPromoteEnv"))
func MapCase[Iface, Concrete scope.Scope, In, Out any](
	fn func(In) (Out, error),
	opts ...scope.Option,
) fx.Option {
	if fn == nil {
		return fx.Error(errors.New("fxscope.MapCase: nil fn"))
	}
	if err := validateCaseTypes[Iface, Concrete]("fxscope.MapCase"); err != nil {
		return fx.Error(err)
	}
	return fx.Options(
		Map[Concrete](fn, opts...),
		fx.Provide(
			fx.Annotate(
				scope.For[Iface, Concrete, Out],
				fx.ResultTags(caseGroupTag),
			),
		),
	)
}

func validateCaseTypes[Iface, Concrete scope.Scope](caller string) error {
	it := reflect.TypeFor[Iface]()
	ct := reflect.TypeFor[Concrete]()
	if it.Kind() != reflect.Interface {
		return fmt.Errorf("%s: %s must be an interface scope type", caller, it)
	}
	if ct.Kind() == reflect.Interface {
		return fmt.Errorf("%s: %s must be a concrete scope type, not an interface", caller, ct)
	}
	if !ct.Implements(it) {
		return fmt.Errorf("%s: concrete scope %s does not implement %s", caller, ct, it)
	}
	return nil
}

func withDefaultName(fn any, opts []scope.Option) []scope.Option {
	name := runtime.FuncForPC(reflect.ValueOf(fn).Pointer()).Name()
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	all := make([]scope.Option, 0, len(opts)+1)
	all = append(all, scope.WithName(name))
	all = append(all, opts...)
	return all
}
