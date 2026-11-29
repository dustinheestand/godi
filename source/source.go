// Package source defines the core functional data-graph types: Scope,
// Source[S, T], Ambient[T], and parallel evaluation helpers.
//
// This package has zero non-stdlib dependencies and no dependency on any DI
// framework or caching strategy.
package source

import "context"

// Scope is a marker interface implemented by explicit scope structs.
// A scope struct holds the request or sub-scope token passed through the graph.
type Scope interface {
	ThisIsAScope()
}

// Source represents a data node within scope S producing a value of type T.
type Source[S Scope, T any] func(context.Context, S) (T, error)

// Ambient represents an unscoped data source that depends only on
// context.Context (e.g. caller identity from transport metadata or clock time).
type Ambient[T any] func(context.Context) (T, error)

// Const returns a Source[S, T] that always yields v with no error.
// Useful for static bindings and test overrides (e.g. fx.Replace).
func Const[S Scope, T any](v T) Source[S, T] {
	return func(context.Context, S) (T, error) {
		return v, nil
	}
}

// ConstErr returns a Source[S, T] that always fails with err.
func ConstErr[S Scope, T any](err error) Source[S, T] {
	return func(context.Context, S) (T, error) {
		var zero T
		return zero, err
	}
}
