// Package fxscope provides Uber fx wiring helpers for scoped source.Source
// graphs and polymorphic scope.Dispatch tables.
//
// Packages source, scope, and fakesource remain stdlib-only; import fxscope
// only in wiring code that uses go.uber.org/fx.
//
// The package splits cleanly into two orthogonal parts:
//
//  1. Composable node bindings ([Binding]): [Provide], [From], [Map], and
//     [MapPure] each return a [Binding][S, T] that embeds fx.Option (so it can
//     be passed directly to fx.Options / fx.New) while preserving [S, T] at
//     compile time.
//  2. Polymorphic dispatch wiring: [Dispatch] declares an exhaustiveness-checked
//     dispatch table, [Case] registers any concrete-scope [Binding] into a
//     dispatch table, [ForwardCase] delegates a concrete scope to an existing
//     source on another scope, and [RegisterScope] declares concrete scopes
//     alongside RPC handlers.
//
// Typical usage:
//
//	// Boundary wiring (once per polymorphic input):
//	fxscope.Dispatch[AuthorScope, AuthorHandle]()
//
//	// Concrete RPC scope registration (alongside handler wiring):
//	fxscope.RegisterScope[DryRunScope]()
//
//	// Pure boundary extraction and transforms (zero fx.In structs):
//	fxscope.From(decodePayload, scope.WithName("payload"))
//	fxscope.Case[AuthorScope](fxscope.Map[DryRunScope](parseAuthor, scope.WithName("dryRunAuthor")))
//	fxscope.MapPure[AuthorScope](deriveTrustLevel, scope.WithName("authorTrust"))
//
//	// Multi-dependency / async fx.In modules:
//	fxscope.Provide(authorProfileModule.produce, scope.WithName("authorProfile"))
//	fxscope.Case[AuthorScope](fxscope.Provide(commitAuthorModule.produce, scope.WithName("commitAuthor")))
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

// ErrMissingDispatchCase is returned at fx startup by Dispatch when a
// registered concrete scope implements the dispatch table's interface scope
// without a matching registered case.
var ErrMissingDispatchCase = errors.New("fxscope: missing dispatch case")

const (
	// caseGroupTag is the shared fx MultiBinder group tag used by Dispatch,
	// Case, and ForwardCase. Because Uber dig keys value groups by
	// (groupName, elementType), distinct (Iface, T) pairs never collide even
	// when sharing this single tag.
	caseGroupTag = `group:"godi_scope_cases"`

	// scopeGroupTag collects concrete scope types registered via RegisterScope,
	// Binding constructors (Provide, From, Map, MapPure), Case, and ForwardCase
	// so Dispatch can verify exhaustiveness at fx startup.
	scopeGroupTag = `group:"godi_concrete_scopes"`
)

type registeredScope struct {
	concreteType reflect.Type
}

// Binding is a typed fx.Option that provides a memoized source.Source[S, T]
// into Uber fx while preserving S and T in the Go type system.
//
// Because Binding embeds fx.Option, any Binding returned by [Provide], [From],
// [Map], or [MapPure] can be passed directly to fx.Options or fx.New, or
// returned from a module helper whose return type is fx.Option. When S is a
// concrete scope type, the Binding also registers S automatically for startup
// exhaustiveness verification by [Dispatch].
//
// Preserving [S, T] lets concrete-scope bindings compose orthogonally with
// [Case] without duplicating *Case variants for every producer shape:
//
//	fxscope.Case[AuthorScope](fxscope.Provide(commitAuthorModule.produce, scope.WithName("commitAuthor")))
//	fxscope.Case[EnvScope](fxscope.From(extractDeploymentEnv, scope.WithName("deploymentEnv")))
//	fxscope.Case[AuthorScope](fxscope.Map[DryRunScope](parseDryRunAuthor, scope.WithName("dryRunAuthor")))
//	fxscope.Case[AuthorScope](fxscope.MapPure[DryRunScope](deriveAuthor, scope.WithName("dryRunAuthor")))
//
// Choosing a constructor:
//   - [Provide]: multi-dependency, I/O, or async fx.In module (wraps scope.Scoped).
//   - [From]: zero-dependency boundary extractor/decoder reading directly from S.
//   - [Map]: fallible 1-input pure transform reading source.Source[S, In] from DI.
//   - [MapPure]: infallible 1-input pure transform reading source.Source[S, In] from DI.
//
// To route a concrete scope to an already-provided source on a different scope
// (such as a shared CommitScope) without adding a new node or double-memoizing,
// use [ForwardCase] instead of creating a Binding.
//
// A zero-valued Binding[S, T]{} has a nil embedded fx.Option and is rejected
// with an fx.Error by [Case].
type Binding[S scope.Scope, T any] struct {
	fx.Option
}

// RegisterScope declares concrete scope type Concrete in fx so every wired
// Dispatch table verifies at startup that Concrete is covered for every
// polymorphic scope interface it implements.
//
// Provide, From, Map, MapPure, Case, and ForwardCase register concrete scopes
// automatically; call RegisterScope explicitly alongside RPC handlers so
// completely unwired scopes are caught at fx startup too.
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

// Dispatch provides a source.Source[Iface, T] that routes each call lazily in
// O(1) by concrete scope type to cases registered via [Case] or [ForwardCase],
// returning an error wrapping scope.ErrUnhandledScope for any concrete scope
// without a registered case.
//
// At fx startup, Dispatch verifies that every concrete scope registered via
// RegisterScope, Provide, From, Map, MapPure, Case, or ForwardCase that
// implements Iface has a registered case, failing with ErrMissingDispatchCase
// if any are missing.
//
// Misconfiguration (non-interface Iface, duplicate cases, or missing cases for
// registered concrete scopes) is reported via fx.Error / fx startup errors
// rather than panicking.
func Dispatch[Iface scope.Scope, T any]() fx.Option {
	it := reflect.TypeFor[Iface]()
	if it.Kind() != reflect.Interface {
		return fx.Error(fmt.Errorf("fxscope.Dispatch: %s must be an interface scope type", it))
	}
	return fx.Provide(
		fx.Annotate(
			func(cases []scope.Case[Iface, T], scopes []registeredScope) (source.Source[Iface, T], error) {
				src, err := scope.Dispatch(cases...)
				if err != nil {
					return nil, err
				}
				if err := verifyExhaustive[Iface, T](cases, scopes); err != nil {
					return nil, err
				}
				return src, nil
			},
			fx.ParamTags(caseGroupTag, scopeGroupTag),
		),
	)
}

// Provide binds a module's produce method as a memoized source.Source[S, T]
// (via scope.Scoped) and returns a composable [Binding][S, T].
//
// M, S, and T are inferred from fn:
//
//	fxscope.Provide(authorProfileModule.produce, scope.WithName("authorProfile"))
//	fxscope.Case[AuthorScope](fxscope.Provide(commitAuthorModule.produce, scope.WithName("commitAuthor")))
//
// If S is a concrete scope type, it is registered automatically for startup
// exhaustiveness checks. Passing a nil fn embeds an fx.Error in the returned
// Binding.
func Provide[M any, S scope.Scope, T any](
	fn func(M, context.Context, S) (T, error),
	opts ...scope.Option,
) Binding[S, T] {
	if fn == nil {
		return Binding[S, T]{Option: fx.Error(errors.New("fxscope.Provide: nil fn"))}
	}
	return Binding[S, T]{
		Option: fx.Options(
			fx.Provide(scope.Scoped(fn, opts...)),
			maybeProvideConcreteScope[S](),
		),
	}
}

// From provides a memoized source.Source[S, T] that extracts or decodes T
// directly from scope S via fn, with zero DI dependencies and no fx.In struct.
//
// Both S and T are inferred from fn:
//
//	fxscope.From(extractWebhookTicket, scope.WithName("commitPromoteTicket"))
//	fxscope.Case[EnvScope](fxscope.From(extractDeploymentEnv, scope.WithName("deploymentEnv")))
func From[S scope.Scope, T any](
	fn func(S) (T, error),
	opts ...scope.Option,
) Binding[S, T] {
	if fn == nil {
		return Binding[S, T]{Option: fx.Error(errors.New("fxscope.From: nil fn"))}
	}
	allOpts := withDefaultName(fn, opts)
	return Binding[S, T]{
		Option: fx.Options(
			fx.Provide(func() source.Source[S, T] {
				return scope.Memoize(func(_ context.Context, s S) (T, error) {
					return fn(s)
				}, allOpts...)
			}),
			maybeProvideConcreteScope[S](),
		),
	}
}

// Map lifts a fallible pure transform fn (In -> (Out, error)) into a memoized
// source.Source[S, Out] that reads source.Source[S, In] from DI and propagates
// upstream errors automatically.
//
// In and Out are inferred from fn, so callers only specify [S]:
//
//	fxscope.Map[CommitPromoteScope](parseWebhookSHA, scope.WithName("commitPromoteSHA"))
//	fxscope.Case[AuthorScope](fxscope.Map[DryRunScope](parseDryRunAuthor, scope.WithName("dryRunAuthor")))
func Map[S scope.Scope, In, Out any](
	fn func(In) (Out, error),
	opts ...scope.Option,
) Binding[S, Out] {
	if fn == nil {
		return Binding[S, Out]{Option: fx.Error(errors.New("fxscope.Map: nil fn"))}
	}
	allOpts := withDefaultName(fn, opts)
	return Binding[S, Out]{
		Option: fx.Options(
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
		),
	}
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
) Binding[S, Out] {
	if fn == nil {
		return Binding[S, Out]{Option: fx.Error(errors.New("fxscope.MapPure: nil fn"))}
	}
	return Map[S](func(in In) (Out, error) {
		return fn(in), nil
	}, withDefaultName(fn, opts)...)
}

// Case wires a concrete-scope [Binding][Concrete, T] into fx and registers its
// source.Source[Concrete, T] into polymorphic scope interface Iface's dispatch
// table (via scope.For).
//
// Concrete and T are inferred from b, so callers only specify [Iface]:
//
//	fxscope.Case[AuthorScope](fxscope.Provide(commitAuthorModule.produce, scope.WithName("commitAuthor")))
//	fxscope.Case[EnvScope](fxscope.From(extractDeploymentEnv, scope.WithName("deploymentEnv")))
//	fxscope.Case[AuthorScope](fxscope.Map[DryRunScope](parseDryRunAuthor, scope.WithName("dryRunAuthor")))
//
// Concrete is registered automatically for startup exhaustiveness verification.
// Misconfiguration (zero Binding, non-interface Iface, interface Concrete, or
// Concrete not implementing Iface) is reported via fx.Error rather than
// panicking.
func Case[Iface, Concrete scope.Scope, T any](b Binding[Concrete, T]) fx.Option {
	if b.Option == nil {
		return fx.Error(errors.New("fxscope.Case: zero Binding (construct via Provide, From, Map, or MapPure)"))
	}
	if err := validateCaseTypes[Iface, Concrete]("fxscope.Case"); err != nil {
		return fx.Error(err)
	}
	return fx.Options(
		b.Option,
		fx.Provide(
			fx.Annotate(
				scope.For[Iface, Concrete, T],
				fx.ResultTags(caseGroupTag),
			),
		),
		provideConcreteScope(reflect.TypeFor[Concrete]()),
	)
}

// ForwardCase registers concrete scope Concrete into TargetIface's dispatch
// table by projecting Concrete via asSource into SourceScope and delegating to
// the existing source.Source[SourceScope, T] from DI.
//
// Concrete and SourceScope are inferred from asSource, so callers only specify
// [TargetIface, T] (matching Dispatch[TargetIface, T]()):
//
//	fxscope.Dispatch[AuthorScope, AuthorHandle]()
//	fxscope.ForwardCase[AuthorScope, AuthorHandle](func(s GitPushScope) CommitScope { return s })
//	fxscope.ForwardCase[AuthorScope, AuthorHandle](func(s GitTagScope) CommitScope { return s })
//
// Use ForwardCase when multiple concrete RPC scopes share a common
// sub-capability (for example, CommitScope) whose derived
// source.Source[CommitScope, T] should satisfy a broader polymorphic dispatch
// table (for example, AuthorScope) without duplicating per-RPC cases or
// introducing ambiguous multi-interface dispatch. Because asSource is checked
// statically by the Go compiler, it also supports forwarding to an existing
// concrete-scope source or projecting a nested sub-scope field.
//
// ForwardCase does not add an extra memoization layer—memoization stays on the
// target source.Source[SourceScope, T] (keyed by the concrete type returned by
// asSource) so callers via TargetIface and callers via SourceScope share one
// singleflight cache entry. It also does not provide source.Source[Concrete, T]
// in fx. Concrete (and SourceScope, if concrete) are registered automatically
// for startup exhaustiveness verification.
//
// Misconfiguration (nil asSource, non-interface TargetIface, interface
// Concrete, Concrete not implementing TargetIface, SourceScope identical to
// TargetIface, or a nil injected source) is reported via fx.Error / fx startup
// errors rather than panicking.
func ForwardCase[TargetIface scope.Scope, T any, Concrete, SourceScope scope.Scope](
	asSource func(Concrete) SourceScope,
) fx.Option {
	if asSource == nil {
		return fx.Error(errors.New("fxscope.ForwardCase: nil asSource"))
	}
	if err := validateCaseTypes[TargetIface, Concrete]("fxscope.ForwardCase"); err != nil {
		return fx.Error(err)
	}
	it := reflect.TypeFor[TargetIface]()
	ct := reflect.TypeFor[Concrete]()
	st := reflect.TypeFor[SourceScope]()
	if st == it {
		return fx.Error(fmt.Errorf("fxscope.ForwardCase: source scope %s must differ from target interface", st))
	}
	return fx.Options(
		fx.Provide(
			fx.Annotate(
				func(src source.Source[SourceScope, T]) (scope.Case[TargetIface, T], error) {
					if src == nil {
						return scope.Case[TargetIface, T]{}, errors.New("fxscope.ForwardCase: nil source")
					}
					return scope.For[TargetIface](source.Source[Concrete, T](func(ctx context.Context, s Concrete) (T, error) {
						return src(ctx, asSource(s))
					}))
				},
				fx.ResultTags(caseGroupTag),
			),
		),
		provideConcreteScope(ct),
		maybeProvideConcreteScope[SourceScope](),
	)
}

func verifyExhaustive[Iface scope.Scope, T any](
	cases []scope.Case[Iface, T],
	scopes []registeredScope,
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
		missing = append(missing, ct.String())
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	srcDesc := fmt.Sprintf("Source[%s, %s]", it, reflect.TypeFor[T]())
	return fmt.Errorf("%w (fxscope.Dispatch for %s): concrete scope(s) %s implement %s without a registered case",
		ErrMissingDispatchCase, srcDesc, strings.Join(missing, ", "), it)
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
