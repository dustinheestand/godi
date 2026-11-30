package source_test

import (
	"context"
	"errors"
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

func (parentScope) ThisIsAScope()       {}
func (p parentScope) baseID() string    { return p.id }
func (p parentScope) extra() string     { return "extra:" + p.id }

type childScope struct {
	parent subScope
	item   string
}

func (childScope) ThisIsAScope() {}

func TestGroupMixedScopesAmbientAndFetchAll(t *testing.T) {
	baseSrc := source.Source[baseScope, string](func(_ context.Context, s baseScope) (string, error) {
		return "base:" + s.baseID(), nil
	})
	parentSrc := source.Const[subScope]("prod")
	var childSrc source.Source[childScope, string] = func(_ context.Context, c childScope) (string, error) {
		return c.item, nil
	}
	var amb source.Ambient[int] = func(context.Context) (int, error) {
		return 42, nil
	}
	plugins := []source.Source[childScope, string]{
		source.Const[childScope]("p1"),
		source.Const[childScope]("p2"),
	}

	cs := childScope{parent: parentScope{id: "req-1"}, item: "api@v1"}
	var (
		base     string
		env      string
		item     string
		num      int
		verdicts []string
	)
	g := source.NewGroup(t.Context())
	// subScope is assignable to baseScope without explicit type arguments.
	baseSrc.Fetch(g, cs.parent, &base)
	parentSrc.Fetch(g, cs.parent, &env)
	childSrc.Fetch(g, cs, &item)
	amb.Fetch(g, &num)
	source.FetchAll(g, cs, plugins, &verdicts)

	if err := g.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if base != "base:req-1" || env != "prod" || item != "api@v1" || num != 42 {
		t.Fatalf("got (%q, %q, %q, %d), want (base:req-1, prod, api@v1, 42)", base, env, item, num)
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

func TestFanOutPreservesOrder(t *testing.T) {
	sources := []source.Source[parentScope, int]{
		source.Const[parentScope](10),
		source.Const[parentScope](20),
		source.Const[parentScope](30),
	}
	got, err := source.FanOut(t.Context(), parentScope{}, sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != 10 || got[1] != 20 || got[2] != 30 {
		t.Fatalf("got %v, want [10 20 30]", got)
	}
}
