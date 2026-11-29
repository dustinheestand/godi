package source_test

import (
	"context"
	"fmt"

	"github.com/dustinheestand/godi/source"
)

type requestScope struct{ Env string }

func (requestScope) ThisIsAScope() {}

type itemScope struct {
	Parent requestScope
	Item   string
}

func (itemScope) ThisIsAScope() {}

func ExampleGroup() {
	envSrc := func(_ context.Context, s requestScope) (string, error) {
		return s.Env, nil
	}
	itemSrc := func(_ context.Context, s itemScope) (string, error) {
		return s.Item, nil
	}
	var caller source.Ambient[string] = func(context.Context) (string, error) {
		return "release-bot", nil
	}

	s := itemScope{
		Parent: requestScope{Env: "prod"},
		Item:   "api@v1.2.0",
	}

	g := source.NewGroup(context.Background())
	env := source.Go(g, s.Parent, envSrc)
	item := source.Go(g, s, itemSrc)
	by := source.GoFunc(g, caller)
	if err := g.Wait(); err != nil {
		panic(err)
	}

	fmt.Printf("env=%s item=%s by=%s\n", *env, *item, *by)
	// Output:
	// env=prod item=api@v1.2.0 by=release-bot
}

func ExampleFanOut() {
	policies := []source.Source[requestScope, string]{
		source.Const[requestScope]("signature:ok"),
		source.Const[requestScope]("vulns:ok"),
		source.Const[requestScope]("freshness:ok"),
	}

	verdicts, err := source.FanOut(context.Background(), requestScope{Env: "prod"}, policies)
	if err != nil {
		panic(err)
	}
	fmt.Println(verdicts)
	// Output:
	// [signature:ok vulns:ok freshness:ok]
}
