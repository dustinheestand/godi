// Package fakesource provides late-bound fake data sources for unit tests.
//
// In a pure data graph, unit tests shouldn't build behavioral mocks for
// getters. Instead, setUp(t, scopeToken) wires the module under test alongside
// a local testController struct whose fields are bound via Producing,
// ProducingEntries, and Ambient:
//
//   - Producing is for dependencies in the module's own scope or an ancestor
//     scope: it verifies that scopeToken was passed through unmutated without
//     requiring tests to enter every ancestor scope back to the root.
//   - ProducingEntries is for dependencies in a scope the code under test
//     actually constructs and enters (such as RPC handlers calling scope.Enter
//     or fan-out modules calling scope.Map): it checks scope entry on ctx,
//     ensures distinct child scopes receive isolated caches, and matches each
//     constructed scope against a late-bound slice of Entry[S, T] values.
//   - Ambient is for context-only ambient sources.
package fakesource

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

// Producing returns a late-bound source.Source[S, T] for unit tests of code
// operating inside scope S (or forwarding an ancestor scope token).
//
// At construction time, Producing takes a deep structural snapshot of expected
// (following pointers, slices, maps, and unexported struct fields). On every
// invocation of the returned source:
//
//  1. It compares the passed scope token against the original snapshot,
//     calling t.Errorf if the code under test substituted or mutated it.
//  2. It dereferences errPtr (if non-nil) and val (if non-nil) lazily at call
//     time, returning (zero, *errPtr) when *errPtr != nil or (*val, nil)
//     otherwise.
//
// Passing nil for val yields the zero value of T; passing nil for errPtr
// yields a nil error. Producing does not require scope.Enter on ctx so unit
// tests don't need to enter ancestor scopes back to the root.
func Producing[S source.Scope, T any](
	t testing.TB,
	expected S,
	val *T,
	errPtr *error,
) source.Source[S, T] {
	t.Helper()
	want := canonicalSnapshot(reflect.ValueOf(expected))
	var src source.Source[S, T]
	src = func(_ context.Context, got S) (T, error) {
		t.Helper()
		if gotSnap := canonicalSnapshot(reflect.ValueOf(got)); gotSnap != want {
			t.Errorf("fakesource.Producing(%s): scope token was mutated or mismatched\nwant: %s\ngot:  %s", src, want, gotSnap)
		}
		var err error
		if errPtr != nil {
			err = *errPtr
		}
		if err != nil {
			var zero T
			return zero, err
		}
		if val == nil {
			var zero T
			return zero, nil
		}
		return *val, nil
	}
	return src
}

// Entry pairs an expected scope value with the Value or Err returned by
// ProducingEntries when invoked with that scope.
type Entry[S source.Scope, T any] struct {
	Scope S
	Value T
	Err   error
}

// ProducingEntries returns a late-bound source.Source[S, T] for testing code
// that constructs and enters scope S (for example, an RPC handler calling
// scope.Enter(ctx, s) or a parent module fanning out across child scopes via
// scope.Map).
//
// On every invocation of the returned source:
//
//  1. It verifies via scope.EnteredCache that S's concrete runtime type was
//     entered on ctx, returning scope.ErrScopeNotEntered if not.
//  2. It verifies that distinct scope values do not share the same entered
//     scope cache (catching fan-out loops that call scope.Enter once outside
//     the loop instead of once per child), calling t.Errorf if violated.
//  3. It dereferences entries lazily and matches got against each entry's Scope
//     by deep structural snapshot, calling t.Errorf on duplicate matching
//     entries or an unexpected scope.
//
// When a matching entry has Err != nil, ProducingEntries returns (zero, entry.Err);
// otherwise it returns (entry.Value, nil). Passing nil for entries behaves like
// an empty slice.
func ProducingEntries[S source.Scope, T any](
	t testing.TB,
	entries *[]Entry[S, T],
) source.Source[S, T] {
	t.Helper()
	var (
		mu         sync.Mutex
		seenCaches = make(map[any]string)
		src        source.Source[S, T]
	)
	src = func(ctx context.Context, got S) (T, error) {
		t.Helper()
		var zero T

		cacheHandle, err := scope.EnteredCache(ctx, got)
		if err != nil {
			return zero, err
		}

		gotSnap := canonicalSnapshot(reflect.ValueOf(got))

		mu.Lock()
		if prev, exists := seenCaches[cacheHandle]; exists && prev != gotSnap {
			mu.Unlock()
			t.Errorf("fakesource.ProducingEntries(%s): two distinct scope values shared one entered scope cache\nfirst:  %s\nsecond: %s", src, prev, gotSnap)
			return zero, nil
		}
		seenCaches[cacheHandle] = gotSnap
		mu.Unlock()

		var slice []Entry[S, T]
		if entries != nil {
			slice = *entries
		}

		var (
			matched bool
			match   Entry[S, T]
		)
		for _, e := range slice {
			if canonicalSnapshot(reflect.ValueOf(e.Scope)) == gotSnap {
				if matched {
					t.Errorf("fakesource.ProducingEntries(%s): duplicate entries registered for scope %s", src, gotSnap)
					return zero, nil
				}
				matched = true
				match = e
			}
		}
		if !matched {
			t.Errorf("fakesource.ProducingEntries(%s): unexpected scope %s", src, gotSnap)
			return zero, nil
		}
		if match.Err != nil {
			return zero, match.Err
		}
		return match.Value, nil
	}
	return src
}

// Ambient returns a late-bound source.Ambient[T] that lazily dereferences
// errPtr (if non-nil) and val (if non-nil) on each invocation.
//
// Passing nil for val yields the zero value of T; passing nil for errPtr
// yields a nil error.
func Ambient[T any](
	t testing.TB,
	val *T,
	errPtr *error,
) source.Ambient[T] {
	t.Helper()
	return func(context.Context) (T, error) {
		t.Helper()
		var err error
		if errPtr != nil {
			err = *errPtr
		}
		if err != nil {
			var zero T
			return zero, err
		}
		if val == nil {
			var zero T
			return zero, nil
		}
		return *val, nil
	}
}
