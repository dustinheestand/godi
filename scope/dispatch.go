package scope

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/dustinheestand/godi/source"
)

// ErrUnhandledScope is returned by a Dispatch source when no registered Case
// matches the concrete scope type and no fallback was supplied.
var ErrUnhandledScope = errors.New("scope: no handler registered for concrete scope type")

// Case adapts a concrete scope's source.Source into an extensible Dispatch
// table for a polymorphic interface scope Iface.
type Case[Iface Scope, T any] struct {
	concreteType reflect.Type
	source       source.Source[Iface, T]
}

// ConcreteType returns the concrete scope type handled by this Case, or nil
// for a zero-valued Case.
func (c Case[Iface, T]) ConcreteType() reflect.Type {
	return c.concreteType
}

// For binds a concrete-scope source.Source[Concrete, T] into a Case for
// polymorphic interface scope Iface.
//
// Use For when an RPC needs an arbitrarily complex, lazily evaluated async
// module tree to produce an input required by a polymorphic scope (rather than
// reading it synchronously from a method on the scope). Contribute Cases into
// a MultiBinder group and combine them with Dispatch.
//
// For returns an error if src is nil, if Iface is not an interface type, or if
// Concrete is not a concrete type implementing Iface.
func For[Iface Scope, Concrete Scope, T any](src source.Source[Concrete, T]) (Case[Iface, T], error) {
	if src == nil {
		return Case[Iface, T]{}, errors.New("scope.For: nil source")
	}
	ct := reflect.TypeFor[Concrete]()
	it := reflect.TypeFor[Iface]()
	if ct.Kind() == reflect.Interface {
		return Case[Iface, T]{}, fmt.Errorf("scope.For: %s must be a concrete scope type, not an interface", ct)
	}
	if it.Kind() != reflect.Interface {
		return Case[Iface, T]{}, fmt.Errorf("scope.For: %s must be an interface scope type", it)
	}
	if !ct.Implements(it) {
		return Case[Iface, T]{}, fmt.Errorf("scope.For: concrete scope %s does not implement %s", ct, it)
	}
	return Case[Iface, T]{
		concreteType: ct,
		source: func(ctx context.Context, s Iface) (T, error) {
			return src(ctx, any(s).(Concrete))
		},
	}, nil
}

// Dispatch builds a source.Source[Iface, T] that lazily routes each call in
// O(1) by reflect.TypeOf(s) to the matching Case.
//
// If no Case matches s's concrete type:
//   - If fallback is non-nil, fallback(ctx, s) is invoked (for example, calling
//     a synchronous accessor interface on simple scopes).
//   - Otherwise, an error wrapping ErrUnhandledScope is returned.
//
// Dispatch returns an error if any Case is zero-valued or if two Cases register
// the same concrete scope type.
func Dispatch[Iface Scope, T any](
	cases []Case[Iface, T],
	fallback source.Source[Iface, T],
) (source.Source[Iface, T], error) {
	table := make(map[reflect.Type]source.Source[Iface, T], len(cases))
	for _, c := range cases {
		if c.concreteType == nil || c.source == nil {
			return nil, errors.New("scope.Dispatch: invalid zero Case (construct via scope.For)")
		}
		if _, dup := table[c.concreteType]; dup {
			return nil, fmt.Errorf("scope.Dispatch: duplicate Case for concrete scope %s", c.concreteType)
		}
		table[c.concreteType] = c.source
	}

	return func(ctx context.Context, s Iface) (T, error) {
		var zero T
		t := reflect.TypeOf(s)
		if t == nil {
			return zero, fmt.Errorf("%w: <nil> %s", ErrUnhandledScope, reflect.TypeFor[Iface]())
		}
		if fn, ok := table[t]; ok {
			return fn(ctx, s)
		}
		if fallback != nil {
			return fallback(ctx, s)
		}
		return zero, fmt.Errorf("%w: %s", ErrUnhandledScope, t)
	}, nil
}
