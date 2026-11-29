// Package fakesource provides late-bound fake data sources for unit tests.
//
// In a pure data graph, tests shouldn't build behavioral mocks for getters.
// Instead, setUp(t, req) constructs the unit under test alongside a local
// testController struct whose fields are bound via fakesource.Producing:
//
//	ctrl := &testController{}
//	sut := myModule{
//	    Bar: fakesource.Producing(t, req, &ctrl.bar, &ctrl.barErr),
//	}
//
// Individual tests then set only the fields they care about (ctrl.bar = 9)
// before calling sut.produce(ctx, req). Every call verifies that req was
// treated as an opaque, unmutated token.
package fakesource

import (
	"context"
	"reflect"
	"testing"

	"github.com/dustinheestand/godi/source"
)

// Producing returns a source.Source[S, T] that verifies the scope token passed
// at call time matches a deep snapshot of expected taken at construction time,
// then lazily reads *val and *errPtr.
//
// Either val or errPtr may be nil (yielding the zero value / nil error).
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

// Ambient returns a late-bound source.Ambient[T] that lazily reads *val and
// *errPtr on each invocation.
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
