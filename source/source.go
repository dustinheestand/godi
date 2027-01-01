// Package source defines the core types and concurrency helpers for modeling a
// program as a scoped, one-way data graph.
//
// Derived values are represented as functions (Source[S, T]) over an explicit
// scope token (Scope), rather than stateless *Getter interfaces whose methods
// accept request data down the call stack. Unscoped context-only reads (such
// as transport auth metadata or a clock) use Ambient[T].
//
// This package uses only the Go standard library and has no dependency on any
// DI container or caching strategy.
package source

import (
	"context"
	"fmt"
	"reflect"
)

// ScopeMarker is the named empty struct parameter for Scope.ThisIsAScope.
//
// Taking a package-qualified marker struct prevents accidental structural
// satisfaction across unrelated packages. Custom polymorphic boundary scope
// interfaces should follow the same pattern: define an exported marker struct
// (e.g., AuthorScopeMarker) alongside a uniquely named marker method
// (e.g., IsAuthorScope(AuthorScopeMarker)). Purely compositional derived
// scopes that introduce no new boundary inputs should embed those boundary
// interfaces without adding a marker method of their own.
type ScopeMarker struct{}

// Scope is a marker interface implemented by explicit scope types.
//
// A scope struct holds the request or sub-scope token passed through a data
// graph. By convention, consumers treat scope tokens as opaque, immutable
// values; only boundary sources inspect fields of the scope struct.
type Scope interface {
	ThisIsAScope(ScopeMarker)
}

// Source represents a data node within scope S that produces a value of type T.
type Source[S Scope, T any] func(context.Context, S) (T, error)

// String returns a human-readable type description ("Source[S, T]") rather than
// a raw function pointer.
func (Source[S, T]) String() string {
	return fmt.Sprintf("Source[%s, %s]", reflect.TypeFor[S](), reflect.TypeFor[T]())
}

// Sources is a slice of homogeneous Source[S, T] nodes (such as a MultiBinder
// plugin group injected via fx's `group:"..."` tag). Defining a named slice
// type allows concurrent evaluation via srcs.Fetch(g, s, &dst) and
// srcs.FanOut(ctx, s) with the same scope assignability as Source.Fetch.
type Sources[S Scope, T any] []Source[S, T]

// String returns a human-readable type description ("Sources[S, T](len)").
func (srcs Sources[S, T]) String() string {
	return fmt.Sprintf("Sources[%s, %s](%d)", reflect.TypeFor[S](), reflect.TypeFor[T](), len(srcs))
}

// Ambient represents an unscoped data source that depends only on
// context.Context (for example, caller identity attached by transport
// middleware or the current time from a clock).
//
// Ambient sources are not memoized by package scope. If a value should be
// memoized for the lifetime of an RPC, model it as a Source on the RPC's Scope.
type Ambient[T any] func(context.Context) (T, error)

// String returns a human-readable type description ("Ambient[T]") rather than
// a raw function pointer.
func (Ambient[T]) String() string {
	return fmt.Sprintf("Ambient[%s]", reflect.TypeFor[T]())
}

// Const returns a Source[S, T] that always yields v with a nil error.
// Useful for static bindings and test overrides (for example, fx.Replace).
func Const[S Scope, T any](v T) Source[S, T] {
	return func(context.Context, S) (T, error) {
		return v, nil
	}
}

// ConstErr returns a Source[S, T] that always returns the zero value of T and err.
func ConstErr[S Scope, T any](err error) Source[S, T] {
	return func(context.Context, S) (T, error) {
		var zero T
		return zero, err
	}
}
