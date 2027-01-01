package source_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dustinheestand/godi/source"
)

type baseScope interface {
	source.Scope
	baseID() string
}

type subScope interface {
	baseScope
	extra() string
}

type parentScope struct{ id string }

func (parentScope) ThisIsAScope(source.ScopeMarker) {}
func (p parentScope) baseID() string                { return p.id }
func (p parentScope) extra() string                 { return "extra:" + p.id }

type childScope struct {
	parent subScope
	item   string
}

func (childScope) ThisIsAScope(source.ScopeMarker) {}

func TestGroupMixedScopesAmbientAndSources(t *testing.T) {
	baseSrc := source.Source[baseScope, string](func(_ context.Context, s baseScope) (string, error) {
		return "base:" + s.baseID(), nil
	})
	basePlugins := source.Sources[baseScope, string]{
		source.Source[baseScope, string](func(_ context.Context, s baseScope) (string, error) {
			return "b1:" + s.baseID(), nil
		}),
		source.Source[baseScope, string](func(_ context.Context, s baseScope) (string, error) {
			return "b2:" + s.baseID(), nil
		}),
	}
	parentSrc := source.Const[subScope]("prod")
	var childSrc source.Source[childScope, string] = func(_ context.Context, c childScope) (string, error) {
		return c.item, nil
	}
	var amb source.Ambient[int] = func(context.Context) (int, error) {
		return 42, nil
	}
	plugins := source.Sources[childScope, string]{
		source.Const[childScope]("p1"),
		source.Const[childScope]("p2"),
	}

	cs := childScope{parent: parentScope{id: "req-1"}, item: "api@v1"}
	var (
		base         string
		baseVerdicts []string
		env          string
		item         string
		num          int
		verdicts     []string
	)
	g := source.NewGroup(t.Context())
	// subScope is assignable to baseScope without explicit type arguments
	// for both Source.Fetch and Sources.Fetch.
	baseSrc.Fetch(g, cs.parent, &base)
	basePlugins.Fetch(g, cs.parent, &baseVerdicts)
	parentSrc.Fetch(g, cs.parent, &env)
	childSrc.Fetch(g, cs, &item)
	amb.Fetch(g, &num)
	plugins.Fetch(g, cs, &verdicts)

	if err := g.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if base != "base:req-1" || env != "prod" || item != "api@v1" || num != 42 {
		t.Fatalf("got (%q, %q, %q, %d), want (base:req-1, prod, api@v1, 42)", base, env, item, num)
	}
	if len(baseVerdicts) != 2 || baseVerdicts[0] != "b1:req-1" || baseVerdicts[1] != "b2:req-1" {
		t.Fatalf("baseVerdicts = %v, want [b1:req-1 b2:req-1]", baseVerdicts)
	}
	if len(verdicts) != 2 || verdicts[0] != "p1" || verdicts[1] != "p2" {
		t.Fatalf("verdicts = %v, want [p1 p2]", verdicts)
	}
}

func TestGroupCancelsSiblingsOnError(t *testing.T) {
	sentinel := errors.New("boom")
	canceled := make(chan struct{})

	var slow source.Source[parentScope, string] = func(ctx context.Context, _ parentScope) (string, error) {
		<-ctx.Done()
		close(canceled)
		return "", ctx.Err()
	}
	failing := source.ConstErr[parentScope, string](sentinel)

	var a, b string
	g := source.NewGroup(t.Context())
	slow.Fetch(g, parentScope{}, &a)
	failing.Fetch(g, parentScope{}, &b)

	err := g.Wait()
	if !errors.Is(err, sentinel) {
		t.Fatalf("got err %v, want %v", err, sentinel)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("expected sibling goroutine context to be cancelled")
	}
}

func TestGroupFetchFuncAndError(t *testing.T) {
	var okVal int
	g := source.NewGroup(t.Context())
	source.FetchFunc(g, func(context.Context) (int, error) { return 7, nil }, &okVal)
	if err := g.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if okVal != 7 {
		t.Fatalf("got %d, want 7", okVal)
	}

	sentinel := errors.New("ambient boom")
	var ambErr source.Ambient[int] = func(context.Context) (int, error) { return 0, sentinel }
	var unused int
	g2 := source.NewGroup(t.Context())
	ambErr.Fetch(g2, &unused)
	if err := g2.Wait(); !errors.Is(err, sentinel) {
		t.Fatalf("got err %v, want %v", err, sentinel)
	}
}

func TestSourcesFanOutPreservesOrderAndHandlesEmptyAndError(t *testing.T) {
	sources := source.Sources[parentScope, int]{
		source.Const[parentScope](10),
		source.Const[parentScope](20),
		source.Const[parentScope](30),
	}
	got, err := sources.FanOut(t.Context(), parentScope{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != 10 || got[1] != 20 || got[2] != 30 {
		t.Fatalf("got %v, want [10 20 30]", got)
	}

	var empty source.Sources[parentScope, int]
	emptyGot, err := empty.FanOut(t.Context(), parentScope{})
	if err != nil || emptyGot != nil {
		t.Fatalf("empty FanOut = (%v, %v), want (nil, nil)", emptyGot, err)
	}
	out := []int{1}
	g := source.NewGroup(t.Context())
	empty.Fetch(g, parentScope{}, &out)
	if err := g.Wait(); err != nil || out != nil {
		t.Fatalf("empty Fetch = (%v, %v), want (nil, nil)", out, err)
	}

	sentinel := errors.New("fanout failed")
	failing := source.Sources[parentScope, int]{
		source.Const[parentScope](1),
		source.ConstErr[parentScope, int](sentinel),
	}
	if _, err := failing.FanOut(t.Context(), parentScope{}); !errors.Is(err, sentinel) {
		t.Fatalf("failing FanOut err = %v, want %v", err, sentinel)
	}
}

func TestString_reflectsOnTypeParameters(t *testing.T) {
	var (
		nilSrc    source.Source[baseScope, string]
		valSrc    = source.Const[parentScope](42)
		srcs      = source.Sources[baseScope, string]{source.Const[baseScope]("a"), source.Const[baseScope]("b")}
		amb       source.Ambient[time.Time]
	)
	if got, want := fmt.Sprint(nilSrc), "Source[source_test.baseScope, string]"; got != want {
		t.Fatalf("nil Source.String() = %q, want %q", got, want)
	}
	if got, want := fmt.Sprint(valSrc), "Source[source_test.parentScope, int]"; got != want {
		t.Fatalf("Source.String() = %q, want %q", got, want)
	}
	if got, want := fmt.Sprint(srcs), "Sources[source_test.baseScope, string](2)"; got != want {
		t.Fatalf("Sources.String() = %q, want %q", got, want)
	}
	if got, want := fmt.Sprint(amb), "Ambient[time.Time]"; got != want {
		t.Fatalf("Ambient.String() = %q, want %q", got, want)
	}
}
