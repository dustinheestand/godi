// Package fakesource provides late-bound fake data sources for unit tests.
//
// In a pure data graph, unit tests shouldn't build behavioral mocks for
// getters. Instead, setUp(t, req) constructs the module under test alongside a
// local testController struct whose fields are bound via Producing and Ambient:
//
//	type testController struct {
//	    bar    int
//	    barErr error
//	}
//
//	func setUp(t *testing.T, req myScope) (myModule, *testController) {
//	    ctrl := &testController{}
//	    sut := myModule{
//	        Bar: fakesource.Producing(t, req, &ctrl.bar, &ctrl.barErr),
//	    }
//	    return sut, ctrl
//	}
//
// Each test then sets only the controller fields it cares about (ctrl.bar = 9)
// before calling sut.produce(ctx, req). Every invocation of a Producing source
// also verifies that req was passed through as an opaque, unmutated token.
package fakesource

import (
	"context"
	"reflect"
	"testing"

	"github.com/dustinheestand/godi/source"
)

// Producing returns a late-bound source.Source[S, T] for unit tests.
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
// yields a nil error.
func Producing[S source.Scope, T any](
	t testing.TB,
	expected S,
	val *T,
	errPtr *error,
) source.Source[S, T] {
	t.Helper()
	want := canonicalSnapshot(reflect.ValueOf(expected))
	return func(_ context.Context, got S) (T, error) {
		t.Helper()
		if gotSnap := canonicalSnapshot(reflect.ValueOf(got)); gotSnap != want {
			t.Errorf("fakesource.Producing: scope token was mutated or mismatched\nwant: %s\ngot:  %s", want, gotSnap)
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
