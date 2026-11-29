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

func (reqScope) ThisIsAScope() {}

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

	ctx := scope.Enter[reqScope](context.Background())
	s := reqScope{UserID: "alice"}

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

	ctx := scope.Enter[reqScope](context.Background())
	_, err1 := src(ctx, reqScope{})
	val2, err2 := src(ctx, reqScope{})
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
	ctx := scope.WithTracer(scope.Enter[reqScope](context.Background()), rec)

	_, _ = src(ctx, reqScope{UserID: "alice"})
	_, _ = src(ctx, reqScope{UserID: "alice"})
	_, _ = src(ctx, reqScope{UserID: "alice"})

	st := rec.Stats()[0]
	fmt.Printf("node=%s computes=%d hits=%d\n", st.Node, st.Computes, st.CacheHits)
	// Output:
	// node=userID computes=1 hits=2
}

type childItemScope struct {
	Parent reqScope
	Item   string
}

func (childItemScope) ThisIsAScope() {}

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
	ctx := scope.Enter[reqScope](context.Background())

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

type polyScope interface {
	scope.Scope
	isPolyScope()
}

type syncPolyScope struct{ user string }

func (syncPolyScope) ThisIsAScope() {}
func (syncPolyScope) isPolyScope()  {}

type asyncPolyScope struct{ token string }

func (asyncPolyScope) ThisIsAScope() {}
func (asyncPolyScope) isPolyScope()  {}

func ExampleDispatch() {
	resolveToken := scope.Memoize(func(_ context.Context, s asyncPolyScope) (string, error) {
		return "resolved:" + s.token, nil
	})

	userSrc := scope.Dispatch(
		[]scope.Case[polyScope, string]{
			scope.For[polyScope](resolveToken),
		},
		func(_ context.Context, s polyScope) (string, error) {
			return s.(syncPolyScope).user, nil
		},
	)

	syncCtx := scope.Enter[syncPolyScope](context.Background())
	u1, _ := userSrc(syncCtx, syncPolyScope{user: "alice"})

	asyncCtx := scope.Enter[asyncPolyScope](context.Background())
	u2, _ := userSrc(asyncCtx, asyncPolyScope{token: "tok-42"})

	fmt.Printf("%s | %s\n", u1, u2)
	// Output:
	// alice | resolved:tok-42
}
