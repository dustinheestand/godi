package scope_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type reqScope struct{ UserID string }

func (reqScope) ThisIsAScope(source.ScopeMarker) {}

type greetingModule struct {
	UserID source.Source[reqScope, string]
	Calls  *atomic.Int32
}

func (m greetingModule) produce(ctx context.Context, s reqScope) (string, error) {
	m.Calls.Add(1)
	id, err := m.UserID(ctx, s)
	if err != nil {
		return "", err
	}
	return "hello " + id, nil
}

func ExampleScoped() {
	var calls atomic.Int32
	ctor := scope.Scoped(greetingModule.produce)
	greeting := ctor(greetingModule{
		UserID: func(_ context.Context, s reqScope) (string, error) { return s.UserID, nil },
		Calls:  &calls,
	})

	s := reqScope{UserID: "alice"}
	ctx := scope.Enter(context.Background(), s)

	first, err := greeting(ctx, s)
	if err != nil {
		panic(err)
	}
	second, err := greeting(ctx, s)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%s | %s | computes=%d\n", first, second, calls.Load())
	// Output:
	// hello alice | hello alice | computes=1
}

func ExampleWithErrorCachePolicy() {
	errTransient := errors.New("temporary outage")
	var attempts atomic.Int32

	src := scope.Memoize(
		func(context.Context, reqScope) (string, error) {
			if attempts.Add(1) == 1 {
				return "", errTransient
			}
			return "ok", nil
		},
		scope.WithErrorCachePolicy(func(err error) bool {
			return !errors.Is(err, errTransient) && scope.DefaultErrorCachePolicy(err)
		}),
	)

	s := reqScope{}
	ctx := scope.Enter(context.Background(), s)
	_, err1 := src(ctx, s)
	val2, err2 := src(ctx, s)
	fmt.Printf("first=%v second=%s err2=%v attempts=%d\n", err1, val2, err2, attempts.Load())
	// Output:
	// first=temporary outage second=ok err2=<nil> attempts=2
}

func ExampleRecorder() {
	src := scope.Memoize(
		func(_ context.Context, s reqScope) (string, error) { return s.UserID, nil },
		scope.WithName("userID"),
	)

	rec := scope.NewRecorder()
	s := reqScope{UserID: "alice"}
	ctx := scope.WithTracer(scope.Enter(context.Background(), s), rec)

	_, _ = src(ctx, s)
	_, _ = src(ctx, s)
	_, _ = src(ctx, s)

	st := rec.Stats()[0]
	fmt.Printf("node=%s computes=%d hits=%d\n", st.Node, st.Computes, st.CacheHits)
	// Output:
	// node=userID computes=1 hits=2
}

type childItemScope struct {
	Parent reqScope
	Item   string
}

func (childItemScope) ThisIsAScope(source.ScopeMarker) {}

func ExampleMap() {
	var parentCalls atomic.Int32
	user := scope.Memoize(func(_ context.Context, s reqScope) (string, error) {
		parentCalls.Add(1)
		return s.UserID, nil
	})
	label := scope.Memoize(func(ctx context.Context, s childItemScope) (string, error) {
		u, err := user(ctx, s.Parent)
		if err != nil {
			return "", err
		}
		return u + ":" + s.Item, nil
	})

	parent := reqScope{UserID: "alice"}
	ctx := scope.Enter(context.Background(), parent)

	out, err := scope.Map(ctx, []string{"api", "web"}, func(item string) childItemScope {
		return childItemScope{Parent: parent, Item: item}
	}, label)
	if err != nil {
		panic(err)
	}
	fmt.Printf("out=%v parentComputes=%d\n", out, parentCalls.Load())
	// Output:
	// out=[alice:api alice:web] parentComputes=1
}

type polyScopeMarker struct{}

type polyScope interface {
	scope.Scope
	isPolyScope(polyScopeMarker)
}

type directPolyScope struct{ user string }

func (directPolyScope) ThisIsAScope(scope.ScopeMarker) {}
func (directPolyScope) isPolyScope(polyScopeMarker)    {}

type asyncPolyScope struct{ token string }

func (asyncPolyScope) ThisIsAScope(scope.ScopeMarker) {}
func (asyncPolyScope) isPolyScope(polyScopeMarker)    {}

func ExampleDispatch() {
	directCase, err := scope.For[polyScope](func(_ context.Context, s directPolyScope) (string, error) {
		return s.user, nil
	})
	if err != nil {
		panic(err)
	}
	resolveToken := scope.Memoize(func(_ context.Context, s asyncPolyScope) (string, error) {
		return "resolved:" + s.token, nil
	})
	asyncCase, err := scope.For[polyScope](resolveToken)
	if err != nil {
		panic(err)
	}
	userSrc, err := scope.Dispatch(directCase, asyncCase)
	if err != nil {
		panic(err)
	}

	s1 := directPolyScope{user: "alice"}
	u1, _ := userSrc(scope.Enter(context.Background(), s1), s1)

	s2 := asyncPolyScope{token: "tok-42"}
	u2, _ := userSrc(scope.Enter(context.Background(), s2), s2)

	fmt.Printf("%s | %s\n", u1, u2)
	// Output:
	// alice | resolved:tok-42
}

type entityScope struct{ ID string }

func (entityScope) ThisIsAScope(scope.ScopeMarker) {}

func ExampleEnterKeyed() {
	var calls atomic.Int32
	fetch := scope.Memoize(func(_ context.Context, s entityScope) (string, error) {
		calls.Add(1)
		return "record:" + s.ID, nil
	})

	ctx := scope.EnterKeyed[entityScope](context.Background())

	a1, _ := fetch(ctx, entityScope{ID: "api@v1"})
	a2, _ := fetch(ctx, entityScope{ID: "api@v1"})
	b1, _ := fetch(ctx, entityScope{ID: "web@v1"})

	fmt.Printf("%s | %s | %s | computes=%d\n", a1, a2, b1, calls.Load())
	// Output:
	// record:api@v1 | record:api@v1 | record:web@v1 | computes=2
}

func ExampleActiveScopes() {
	ctx := scope.Enter(context.Background(), reqScope{UserID: "alice"})
	ctx = scope.EnterKeyed[entityScope](ctx)
	ctx = scope.Enter(ctx, childItemScope{Item: "api@v1"})

	fmt.Println(scope.ActiveScopes(ctx))
	// Output:
	// [scope_test.reqScope scope_test.entityScope (keyed) scope_test.childItemScope]
}
