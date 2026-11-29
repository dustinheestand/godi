package source_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dustinheestand/godi/source"
)

type parentScope struct{ id string }

func (parentScope) ThisIsAScope() {}

type childScope struct {
	parent parentScope
	item   string
}

func (childScope) ThisIsAScope() {}

func TestGroupMixedScopesAndAmbient(t *testing.T) {
	parentSrc := source.Const[parentScope]("prod")
	childSrc := func(_ context.Context, c childScope) (string, error) {
		return c.item, nil
	}
	var amb source.Ambient[int] = func(context.Context) (int, error) {
		return 42, nil
	}

	cs := childScope{parent: parentScope{id: "req-1"}, item: "api@v1"}
	g := source.NewGroup(context.Background())
	env := source.Go(g, cs.parent, parentSrc)
	item := source.Go(g, cs, childSrc)
	num := source.GoFunc(g, amb)

	if err := g.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if *env != "prod" || *item != "api@v1" || *num != 42 {
		t.Fatalf("got (%q, %q, %d), want (prod, api@v1, 42)", *env, *item, *num)
	}
}

func TestGroupCancelsSiblingsOnError(t *testing.T) {
	sentinel := errors.New("boom")
	canceled := make(chan struct{})

	slow := func(ctx context.Context, _ parentScope) (string, error) {
		<-ctx.Done()
		close(canceled)
		return "", ctx.Err()
	}
	failing := source.ConstErr[parentScope, string](sentinel)

	g := source.NewGroup(context.Background())
	_ = source.Go(g, parentScope{}, slow)
	_ = source.Go(g, parentScope{}, failing)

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

func TestFanOutPreservesOrder(t *testing.T) {
	sources := []source.Source[parentScope, int]{
		source.Const[parentScope](10),
		source.Const[parentScope](20),
		source.Const[parentScope](30),
	}
	got, err := source.FanOut(context.Background(), parentScope{}, sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != 10 || got[1] != 20 || got[2] != 30 {
		t.Fatalf("got %v, want [10 20 30]", got)
	}
}
