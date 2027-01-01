// Package fxscope provides Uber fx wiring helpers for scoped source.Source
// graphs and polymorphic scope.Dispatch tables.
//
// Packages source, scope, and fakesource remain stdlib-only; import fxscope
// only in wiring code that uses go.uber.org/fx.
//
// Typical usage combines declarative boundary/transform helpers (From, FromCase,
// Map, MapPure, MapCase) with full fx.In modules (ProvideCase, scope.Scoped),
// concrete-to-interface case forwarding (ForwardCase), concrete scope
// registration (RegisterScope), and polymorphic dispatch tables (Dispatch,
// DispatchOnly) that verify exhaustiveness at fx startup:
//
//	// Boundary wiring (once per polymorphic input):
//	fxscope.DispatchOnly[AuthorScope, AuthorHandle]()
//
//	// Concrete RPC scope registration (alongside handler wiring):
//	fxscope.RegisterScope[DryRunScope]()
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
	"slices"
	"strings"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

// ErrMissingDispatchCase is returned at fx startup by Dispatch or DispatchOnly
// when a registered concrete scope implements the dispatch table's interface
// scope without a matching case (or sync fallback for Dispatch).
var ErrMissingDispatchCase = errors.New("fxscope: missing dispatch case")

const (
	// caseGroupTag is the shared fx MultiBinder group tag used by Dispatch,
	// DispatchOnly, ProvideCase, FromCase, MapCase, and ForwardCase. Because
	// Uber dig keys value groups by (groupName, elementType), distinct
	// (Iface, T) pairs never collide even when sharing this single tag.
	caseGroupTag = `group:"godi_scope_cases"`

	// scopeGroupTag collects concrete scope types registered via RegisterScope,
	// ProvideCase, FromCase, MapCase, ForwardCase, From, and Map so Dispatch
	// and DispatchOnly can verify exhaustiveness at fx startup.
	scopeGroupTag = `group:"godi_concrete_scopes"`
)

type registeredScope struct {
	concreteType reflect.Type
}

// RegisterScope declares concrete scope type Concrete in fx so every wired
// Dispatch and DispatchOnly table verifies at startup that Concrete is covered
// for every polymorphic scope interface it implements.
//
// ProvideCase, FromCase, MapCase, ForwardCase, From, and Map register concrete
// scopes automatically; call RegisterScope explicitly alongside RPC handlers
// (or sync-only concrete scopes) so completely unwired scopes are caught at fx
// startup too.
//
// Calling RegisterScope multiple times for the same concrete type is safe
// (registrations are deduplicated). Passing an interface type returns an
// fx.Error.
func RegisterScope[Concrete scope.Scope]() fx.Option {
	ct := reflect.TypeFor[Concrete]()
	if ct.Kind() == reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.RegisterScope: %s must be a concrete scope type, not an interface", ct))
	}
	return provideConcreteScope(ct)
}

func provideConcreteScope(ct reflect.Type) fx.Option {
	return fx.Provide(
		fx.Annotate(
			func() registeredScope {
				return registeredScope{concreteType: ct}
			},
			fx.ResultTags(scopeGroupTag),
		),
	)
}

func maybeProvideConcreteScope[S scope.Scope]() fx.Option {
	st := reflect.TypeFor[S]()
	if st.Kind() == reflect.Interface {
		return fx.Options()
	}
	return provideConcreteScope(st)
}

// Dispatch provides a source.Source[Iface, T] that routes each call lazily by
// concrete scope type:
//  1. If a case was registered for the concrete scope via ProvideCase[Iface],
//     FromCase[Iface], MapCase[Iface, Concrete], or ForwardCase[Iface, ...],
//     that scoped source is invoked.
//  2. Otherwise, if the concrete scope implements Sync, syncFn(s) is returned.
//  3. Otherwise, an error wrapping scope.ErrUnhandledScope is returned.
//
// Sync and T are inferred from syncFn, allowing concise interface method
// expressions such as fxscope.Dispatch[AuthorScope](SyncAuthorScope.AuthorHandle).
//
// At fx startup, Dispatch verifies that every concrete scope registered via
// RegisterScope, ProvideCase, FromCase, MapCase, ForwardCase, From, or Map
// that implements Iface either has a registered case or implements Sync,
// failing with ErrMissingDispatchCase if any are uncovered.
//
// Misconfiguration (nil syncFn, non-interface Iface or Sync, Sync not
// implementing Iface, duplicate cases, or missing cases for registered concrete
// scopes) is reported via fx.Error / fx startup errors rather than panicking.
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
			func(cases []scope.Case[Iface, T], scopes []registeredScope) (source.Source[Iface, T], error) {
				src, err := scope.Dispatch(cases, func(_ context.Context, s Iface) (T, error) {
					if syncScope, ok := any(s).(Sync); ok {
						return syncFn(syncScope), nil
					}
					var zero T
					return zero, fmt.Errorf("%w: %T neither implements %s nor has a registered case",
						scope.ErrUnhandledScope, s, st)
				})
				if err != nil {
					return nil, err
				}
				if err := verifyExhaustive[Iface, T]("fxscope.Dispatch", cases, scopes, st); err != nil {
					return nil, err
				}
				return src, nil
			},
			fx.ParamTags(caseGroupTag, scopeGroupTag),
		),
	)
}

// DispatchOnly provides a source.Source[Iface, T] that routes strictly to cases
// registered via ProvideCase[Iface], FromCase[Iface], MapCase[Iface, Concrete],
// or ForwardCase[Iface, ...], returning an error wrapping
// scope.ErrUnhandledScope for any concrete scope without a registered case.
//
// At fx startup, DispatchOnly verifies that every concrete scope registered via
// RegisterScope, ProvideCase, FromCase, MapCase, ForwardCase, From, or Map
// that implements Iface has a registered case, failing with
// ErrMissingDispatchCase if any are missing.
//
// Misconfiguration (non-interface Iface, duplicate cases, or missing cases for
// registered concrete scopes) is reported via fx.Error / fx startup errors
// rather than panicking.
func DispatchOnly[Iface scope.Scope, T any]() fx.Option {
	it := reflect.TypeFor[Iface]()
	if it.Kind() != reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.DispatchOnly: %s must be an interface scope type", it))
	}
	return fx.Provide(
		fx.Annotate(
			func(cases []scope.Case[Iface, T], scopes []registeredScope) (source.Source[Iface, T], error) {
				src, err := scope.Dispatch(cases, nil)
				if err != nil {
					return nil, err
				}
				if err := verifyExhaustive[Iface, T]("fxscope.DispatchOnly", cases, scopes, nil); err != nil {
					return nil, err
				}
				return src, nil
			},
			fx.ParamTags(caseGroupTag, scopeGroupTag),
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
		provideConcreteScope(reflect.TypeFor[Concrete]()),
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
	return fx.Options(
		fx.Provide(func() source.Source[S, T] {
			return scope.Memoize(func(_ context.Context, s S) (T, error) {
				return fn(s)
			}, allOpts...)
		}),
		maybeProvideConcreteScope[S](),
	)
}

// FromCase extracts or decodes T directly from concrete scope Concrete via fn
// (with zero DI dependencies) into a memoized source.Source[Concrete, T] and
// registers it into polymorphic scope interface Iface's dispatch table.
//
// Concrete and T are inferred from fn, so callers only specify [Iface]:
//
//	fxscope.FromCase[EnvScope](extractDeploymentEnv, scope.WithName("deploymentEnv"))
func FromCase[Iface, Concrete scope.Scope, T any](
	fn func(Concrete) (T, error),
	opts ...scope.Option,
) fx.Option {
	if fn == nil {
		return fx.Error(errors.New("fxscope.FromCase: nil fn"))
	}
	if err := validateCaseTypes[Iface, Concrete]("fxscope.FromCase"); err != nil {
		return fx.Error(err)
	}
	return fx.Options(
		From(fn, opts...),
		fx.Provide(
			fx.Annotate(
				scope.For[Iface, Concrete, T],
				fx.ResultTags(caseGroupTag),
			),
		),
	)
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
	return fx.Options(
		fx.Provide(func(in source.Source[S, In]) source.Source[S, Out] {
			return scope.Memoize(func(ctx context.Context, s S) (Out, error) {
				v, err := in(ctx, s)
				if err != nil {
					var zero Out
					return zero, err
				}
				return fn(v)
			}, allOpts...)
		}),
		maybeProvideConcreteScope[S](),
	)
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

// ForwardCase registers concrete scope Concrete into TargetIface's dispatch
// table by forwarding calls to an existing polymorphic
// source.Source[SourceIface, T] from DI.
//
// Use ForwardCase when multiple concrete RPC scopes share a common
// sub-capability (for example, CommitScope) whose derived
// source.Source[CommitScope, T] should satisfy a broader polymorphic dispatch
// table (for example, AuthorScope) without duplicating per-RPC cases or
// introducing ambiguous multi-interface dispatch:
//
//	fxscope.ForwardCase[AuthorScope, GitPushScope, CommitScope, AuthorHandle]()
//	fxscope.ForwardCase[AuthorScope, GitTagScope, CommitScope, AuthorHandle]()
//
// ForwardCase does not add an extra memoization layer—memoization stays on the
// target source.Source[SourceIface, T] (keyed by Concrete's concrete type) so
// callers via TargetIface and callers via SourceIface share one singleflight
// cache entry. It also does not provide source.Source[Concrete, T] in fx.
// Concrete is registered automatically for startup exhaustiveness verification.
//
// Misconfiguration (non-interface TargetIface or SourceIface, identical
// TargetIface and SourceIface, interface Concrete, Concrete not implementing
// both TargetIface and SourceIface, or a nil injected source) is reported via
// fx.Error / fx startup errors rather than panicking.
func ForwardCase[TargetIface, Concrete, SourceIface scope.Scope, T any]() fx.Option {
	if err := validateCaseTypes[TargetIface, Concrete]("fxscope.ForwardCase"); err != nil {
		return fx.Error(err)
	}
	it := reflect.TypeFor[TargetIface]()
	ct := reflect.TypeFor[Concrete]()
	st := reflect.TypeFor[SourceIface]()
	if st.Kind() != reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.ForwardCase: %s must be an interface scope type", st))
	}
	if st == it {
		return fx.Error(fmt.Errorf("fxscope.ForwardCase: source interface %s must differ from target interface", st))
	}
	if !ct.Implements(st) {
		return fx.Error(fmt.Errorf("fxscope.ForwardCase: concrete scope %s does not implement %s", ct, st))
	}
	return fx.Options(
		fx.Provide(
			fx.Annotate(
				func(src source.Source[SourceIface, T]) (scope.Case[TargetIface, T], error) {
					if src == nil {
						return scope.Case[TargetIface, T]{}, errors.New("fxscope.ForwardCase: nil source")
					}
					return scope.For[TargetIface](source.Source[Concrete, T](func(ctx context.Context, s Concrete) (T, error) {
						return src(ctx, any(s).(SourceIface))
					}))
				},
				fx.ResultTags(caseGroupTag),
			),
		),
		provideConcreteScope(ct),
	)
}

func verifyExhaustive[Iface scope.Scope, T any](
	caller string,
	cases []scope.Case[Iface, T],
	scopes []registeredScope,
	syncType reflect.Type,
) error {
	it := reflect.TypeFor[Iface]()
	covered := make(map[reflect.Type]bool, len(cases))
	for _, c := range cases {
		covered[c.ConcreteType()] = true
	}
	seen := make(map[reflect.Type]bool, len(scopes))
	var missing []string
	for _, rs := range scopes {
		ct := rs.concreteType
		if seen[ct] {
			continue
		}
		seen[ct] = true
		if !ct.Implements(it) {
			continue
		}
		if covered[ct] {
			continue
		}
		if syncType != nil && ct.Implements(syncType) {
			continue
		}
		missing = append(missing, ct.String())
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	srcDesc := fmt.Sprintf("Source[%s, %s]", it, reflect.TypeFor[T]())
	if syncType != nil {
		return fmt.Errorf("%w (%s for %s): concrete scope(s) %s implement %s without implementing %s or registering a case",
			ErrMissingDispatchCase, caller, srcDesc, strings.Join(missing, ", "), it, syncType)
	}
	return fmt.Errorf("%w (%s for %s): concrete scope(s) %s implement %s without a registered case",
		ErrMissingDispatchCase, caller, srcDesc, strings.Join(missing, ", "), it)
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
