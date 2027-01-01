package fakesource_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
)

type sampleReq struct {
	Name string
	Tags []string
}

type sampleScope struct {
	Req   *sampleReq
	token string
}

func (sampleScope) ThisIsAScope(scope.ScopeMarker) {}

type spyTB struct {
	testing.TB
	errors []string
}

func (s *spyTB) Helper() {}
func (s *spyTB) Errorf(format string, args ...any) {
	s.errors = append(s.errors, fmt.Sprintf(format, args...))
}

func TestProducingLateBinding(t *testing.T) {
	req := sampleScope{
		Req:   &sampleReq{Name: "release-1", Tags: []string{"a", "b"}},
		token: "opaque",
	}

	var (
		bar    int
		barErr error
	)
	src := fakesource.Producing(t, req, &bar, &barErr)

	bar = 9
	got, err := src(context.Background(), req)
	if err != nil || got != 9 {
		t.Fatalf("got (%d, %v), want (9, nil)", got, err)
	}

	sentinel := errors.New("upstream failed")
	barErr = sentinel
	_, err = src(context.Background(), req)
	if !errors.Is(err, sentinel) {
		t.Fatalf("got err %v, want %v", err, sentinel)
	}
}

func TestAmbientLateBinding(t *testing.T) {
	var (
		caller    string
		callerErr error
	)
	amb := fakesource.Ambient(t, &caller, &callerErr)

	caller = "releng-bot"
	got, err := amb(context.Background())
	if err != nil || got != "releng-bot" {
		t.Fatalf("got (%q, %v), want (releng-bot, nil)", got, err)
	}

	sentinel := errors.New("unauthenticated")
	callerErr = sentinel
	_, err = amb(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("got err %v, want %v", err, sentinel)
	}
}

func TestProducingDetectsInPlaceMutation(t *testing.T) {
	spy := &spyTB{TB: t}
	req := sampleScope{
		Req:   &sampleReq{Name: "release-1", Tags: []string{"a", "b"}},
		token: "opaque",
	}
	var out string
	src := fakesource.Producing(spy, req, &out, nil)

	req.Req.Tags[1] = "mutated"
	_, _ = src(context.Background(), req)

	if len(spy.errors) == 0 {
		t.Fatal("expected fakesource.Producing to flag in-place scope mutation, got no errors")
	}
	if !strings.Contains(spy.errors[0], "Source[fakesource_test.sampleScope, string]") ||
		!strings.Contains(spy.errors[0], "mutated or mismatched") {
		t.Fatalf("unexpected error message: %q", spy.errors[0])
	}
}

func TestProducingDetectsDifferentScopeToken(t *testing.T) {
	spy := &spyTB{TB: t}
	req1 := sampleScope{Req: &sampleReq{Name: "one"}, token: "t1"}
	req2 := sampleScope{Req: &sampleReq{Name: "one"}, token: "t2"}

	var out string
	src := fakesource.Producing(spy, req1, &out, nil)
	_, _ = src(context.Background(), req2)

	if len(spy.errors) == 0 {
		t.Fatal("expected fakesource.Producing to flag different unexported scope field")
	}
}

type childScope struct {
	Parent sampleScope
	Item   string
}

func (childScope) ThisIsAScope(scope.ScopeMarker) {}

func TestProducingEntries_matchesPerChildScopeAndWorksWithScopeMap(t *testing.T) {
	parent := sampleScope{Req: &sampleReq{Name: "rel", Tags: []string{"prod"}}, token: "p"}
	var entries []fakesource.Entry[childScope, string]
	src := fakesource.ProducingEntries(t, &entries)

	entries = []fakesource.Entry[childScope, string]{
		{Scope: childScope{Parent: parent, Item: "a"}, Value: "ok-a"},
		{Scope: childScope{Parent: parent, Item: "b"}, Value: "ok-b"},
	}

	got, err := scope.Map(t.Context(), []string{"a", "b"}, func(item string) childScope {
		return childScope{Parent: parent, Item: item}
	}, src)
	if err != nil {
		t.Fatalf("scope.Map: %v", err)
	}
	if len(got) != 2 || got[0] != "ok-a" || got[1] != "ok-b" {
		t.Fatalf("got %v, want [ok-a ok-b]", got)
	}
}

func TestProducingEntries_returnsMatchingEntryError(t *testing.T) {
	boom := errors.New("child failed")
	s := childScope{Item: "bad"}
	entries := []fakesource.Entry[childScope, string]{
		{Scope: s, Err: boom},
	}
	src := fakesource.ProducingEntries(t, &entries)

	ctx := scope.Enter(t.Context(), s)
	if _, err := src(ctx, s); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}

func TestProducingEntries_requiresEnteredScope(t *testing.T) {
	entries := []fakesource.Entry[childScope, string]{
		{Scope: childScope{Item: "a"}, Value: "ok"},
	}
	src := fakesource.ProducingEntries(t, &entries)

	if _, err := src(t.Context(), childScope{Item: "a"}); !errors.Is(err, scope.ErrScopeNotEntered) {
		t.Fatalf("got err %v, want ErrScopeNotEntered", err)
	}
}

func TestProducingEntries_detectsDistinctScopesSharingOneEnteredCache(t *testing.T) {
	spy := &spyTB{TB: t}
	entries := []fakesource.Entry[childScope, string]{
		{Scope: childScope{Item: "a"}, Value: "ok-a"},
		{Scope: childScope{Item: "b"}, Value: "ok-b"},
	}
	src := fakesource.ProducingEntries(spy, &entries)

	// Buggy caller enters childScope once outside the loop and reuses ctx for both items.
	sharedCtx := scope.Enter(t.Context(), childScope{})
	if _, err := src(sharedCtx, childScope{Item: "a"}); err != nil {
		t.Fatalf("first call err: %v", err)
	}
	if _, err := src(sharedCtx, childScope{Item: "b"}); err != nil {
		t.Fatalf("second call err: %v", err)
	}
	if len(spy.errors) != 1 || !strings.Contains(spy.errors[0], "shared one entered scope cache") {
		t.Fatalf("expected shared-cache error, got %v", spy.errors)
	}
}

func TestProducingEntries_allowsRepeatedCallsForSameScopeInSameCache(t *testing.T) {
	entries := []fakesource.Entry[childScope, string]{
		{Scope: childScope{Item: "a"}, Value: "ok-a"},
	}
	src := fakesource.ProducingEntries(t, &entries)

	s := childScope{Item: "a"}
	ctx := scope.Enter(t.Context(), s)
	for range 2 {
		got, err := src(ctx, s)
		if err != nil || got != "ok-a" {
			t.Fatalf("got (%q, %v), want (ok-a, nil)", got, err)
		}
	}
}

func TestProducingEntries_flagsUnexpectedAndDuplicateScopes(t *testing.T) {
	t.Run("unexpected scope", func(t *testing.T) {
		spy := &spyTB{TB: t}
		entries := []fakesource.Entry[childScope, string]{
			{Scope: childScope{Item: "a"}, Value: "ok-a"},
		}
		src := fakesource.ProducingEntries(spy, &entries)

		s := childScope{Item: "unexpected"}
		ctx := scope.Enter(t.Context(), s)
		_, _ = src(ctx, s)
		if len(spy.errors) != 1 || !strings.Contains(spy.errors[0], "unexpected scope") {
			t.Fatalf("expected unexpected-scope error, got %v", spy.errors)
		}
	})

	t.Run("duplicate entries", func(t *testing.T) {
		spy := &spyTB{TB: t}
		entries := []fakesource.Entry[childScope, string]{
			{Scope: childScope{Item: "a"}, Value: "first"},
			{Scope: childScope{Item: "a"}, Value: "second"},
		}
		src := fakesource.ProducingEntries(spy, &entries)

		s := childScope{Item: "a"}
		ctx := scope.Enter(t.Context(), s)
		_, _ = src(ctx, s)
		if len(spy.errors) != 1 || !strings.Contains(spy.errors[0], "duplicate entries") {
			t.Fatalf("expected duplicate-entries error, got %v", spy.errors)
		}
	})
}

type keyedScope struct{ ID string }

func (keyedScope) ThisIsAScope(scope.ScopeMarker) {}

func TestProducingEntries_worksWithEnterKeyed(t *testing.T) {
	entries := []fakesource.Entry[keyedScope, string]{
		{Scope: keyedScope{ID: "api@v1"}, Value: "rec-api"},
		{Scope: keyedScope{ID: "web@v1"}, Value: "rec-web"},
	}
	src := fakesource.ProducingEntries(t, &entries)

	ctx := scope.EnterKeyed[keyedScope](t.Context())
	for _, want := range []struct {
		id  string
		val string
	}{
		{"api@v1", "rec-api"},
		{"api@v1", "rec-api"},
		{"web@v1", "rec-web"},
	} {
		got, err := src(ctx, keyedScope{ID: want.id})
		if err != nil || got != want.val {
			t.Fatalf("key %s: got (%q, %v), want (%q, nil)", want.id, got, err, want.val)
		}
	}
}
