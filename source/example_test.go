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
	var envSrc source.Source[requestScope, string] = func(_ context.Context, s requestScope) (string, error) {
		return s.Env, nil
	}
	var itemSrc source.Source[itemScope, string] = func(_ context.Context, s itemScope) (string, error) {
		return s.Item, nil
	}
	var caller source.Ambient[string] = func(context.Context) (string, error) {
		return "release-bot", nil
	}
	policies := []source.Source[itemScope, string]{
		source.Const[itemScope]("sig:ok"),
		source.Const[itemScope]("vuln:ok"),
	}

	s := itemScope{
		Parent: requestScope{Env: "prod"},
		Item:   "api@v1.2.0",
	}

	var (
		env      string
		item     string
		by       string
		verdicts []string
	)
	g := source.NewGroup(context.Background())
	envSrc.Fetch(g, s.Parent, &env)
	itemSrc.Fetch(g, s, &item)
	caller.Fetch(g, &by)
	source.FetchAll(g, s, policies, &verdicts)
	if err := g.Wait(); err != nil {
		panic(err)
	}

	fmt.Printf("env=%s item=%s by=%s verdicts=%v\n", env, item, by, verdicts)
	// Output:
	// env=prod item=api@v1.2.0 by=release-bot verdicts=[sig:ok vuln:ok]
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
