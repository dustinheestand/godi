package scope_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type parentScope struct{ id string }

func (parentScope) ThisIsAScope(source.ScopeMarker) {}

type childScope struct {
	parent parentScope
	item   string
}

func (childScope) ThisIsAScope(source.ScopeMarker) {}

type ifaceScope interface {
	scope.Scope
	ID() string
}

type concreteIfaceScope struct{ id string }

func (concreteIfaceScope) ThisIsAScope(source.ScopeMarker) {}
func (c concreteIfaceScope) ID() string                    { return c.id }

func TestSingleflightMemoization(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		gate := make(chan struct{})

		src := scope.Memoize(func(_ context.Context, s parentScope) (string, error) {
			calls.Add(1)
			<-gate
			return "val:" + s.id, nil
		}, scope.WithName("expensive"))

		rec := scope.NewRecorder()
		s := parentScope{id: "req-1"}
		ctx := scope.WithTracer(scope.Enter(t.Context(), s), rec)

		const workers = 6
		results := make([]string, workers)
		errs := make([]error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				results[i], errs[i] = src(ctx, s)
			})
		}

		synctest.Wait()
		close(gate)
		wg.Wait()

		if got := calls.Load(); got != 1 {
			t.Fatalf("expected exactly 1 compute under concurrency, got %d", got)
		}
		for i := range workers {
			if errs[i] != nil {
				t.Fatalf("worker %d err: %v", i, errs[i])
			}
			if results[i] != "val:req-1" {
				t.Fatalf("worker %d got %q, want %q", i, results[i], "val:req-1")
			}
		}

		got, err := src(ctx, s)
		if err != nil || got != "val:req-1" {
			t.Fatalf("cached call got (%q, %v)", got, err)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected cache hit on subsequent call, got %d computes", calls.Load())
		}

		stats := rec.Stats()
		if len(stats) != 1 || stats[0].Computes != 1 || stats[0].CacheHits != workers {
			t.Fatalf("unexpected trace stats: %+v", stats)
		}
	})
}

func TestDefaultErrorCachePolicy(t *testing.T) {
	t.Run("caches domain errors", func(t *testing.T) {
		var calls atomic.Int32
		sentinel := errors.New("boom")
		src := scope.Memoize(func(ctx context.Context, s parentScope) (int, error) {
			calls.Add(1)
			return 0, sentinel
		})
		s := parentScope{}
		ctx := scope.Enter(t.Context(), s)

		_, err1 := src(ctx, s)
		_, err2 := src(ctx, s)
		if !errors.Is(err1, sentinel) || !errors.Is(err2, sentinel) {
			t.Fatalf("got errors (%v, %v), want %v", err1, err2, sentinel)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected domain error to be cached (1 call), got %d", calls.Load())
		}
	})

	t.Run("does not cache context.Canceled or DeadlineExceeded", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
		}{
			{"canceled", context.Canceled},
			{"deadline_exceeded", context.DeadlineExceeded},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var calls atomic.Int32
				src := scope.Memoize(func(ctx context.Context, s parentScope) (string, error) {
					if calls.Add(1) == 1 {
						return "", tc.err
					}
					return "recovered", nil
				})
				s := parentScope{}
				ctx := scope.Enter(t.Context(), s)

				if _, err := src(ctx, s); !errors.Is(err, tc.err) {
					t.Fatalf("first call err = %v, want %v", err, tc.err)
				}
				got, err := src(ctx, s)
				if err != nil || got != "recovered" {
					t.Fatalf("second call got (%q, %v), want (recovered, nil)", got, err)
				}
				if calls.Load() != 2 {
					t.Fatalf("expected retry after %v, got %d calls", tc.err, calls.Load())
				}
			})
		}
	})

	t.Run("custom policy CacheNoErrors retries domain errors", func(t *testing.T) {
		var calls atomic.Int32
		src := scope.Memoize(func(ctx context.Context, s parentScope) (string, error) {
			if calls.Add(1) == 1 {
				return "", errors.New("transient")
			}
			return "ok", nil
		}, scope.CacheNoErrors())
		s := parentScope{}
		ctx := scope.Enter(t.Context(), s)

		if _, err := src(ctx, s); err == nil {
			t.Fatal("expected first call to fail")
		}
		got, err := src(ctx, s)
		if err != nil || got != "ok" {
			t.Fatalf("second call got (%q, %v), want (ok, nil)", got, err)
		}
	})
}

func TestSingleflightCallerTimeoutDoesNotPoisonSibling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		gate := make(chan struct{})
		started := make(chan struct{}, 1)

		src := scope.Memoize(func(ctx context.Context, s parentScope) (string, error) {
			calls.Add(1)
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-gate:
				return "shared-ok", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})

		s := parentScope{}
		ctx := scope.Enter(t.Context(), s)
		shortCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()

		errCh := make(chan error, 1)
		resCh := make(chan string, 1)

		go func() {
			_, err := src(shortCtx, s)
			errCh <- err
		}()
		<-started
		go func() {
			v, err := src(ctx, s)
			if err != nil {
				resCh <- "ERR:" + err.Error()
				return
			}
			resCh <- v
		}()
		synctest.Wait()

		if err := <-errCh; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("caller 1 err = %v, want DeadlineExceeded", err)
		}
		close(gate)
		if got := <-resCh; got != "shared-ok" {
			t.Fatalf("caller 2 got %q, want shared-ok", got)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected 1 singleflight compute, got %d", calls.Load())
		}
	})
}

func TestNestedScopeCacheIsolationAndParentSharing(t *testing.T) {
	var parentCalls atomic.Int32
	var childCalls atomic.Int32

	parentSrc := scope.Memoize(func(ctx context.Context, p parentScope) (string, error) {
		parentCalls.Add(1)
		return "parent:" + p.id, nil
	})
	childSrc := scope.Memoize(func(ctx context.Context, c childScope) (string, error) {
		childCalls.Add(1)
		pv, err := parentSrc(ctx, c.parent)
		if err != nil {
			return "", err
		}
		return pv + "/" + c.item, nil
	})

	p := parentScope{id: "bundle-1"}
	parentCtx := scope.Enter(t.Context(), p)

	for _, item := range []string{"art-a", "art-b"} {
		cs := childScope{parent: p, item: item}
		childCtx := scope.Enter(parentCtx, cs)

		v1, err := childSrc(childCtx, cs)
		if err != nil {
			t.Fatal(err)
		}
		v2, err := childSrc(childCtx, cs)
		if err != nil {
			t.Fatal(err)
		}
		want := "parent:bundle-1/" + item
		if v1 != want || v2 != want {
			t.Fatalf("got (%q, %q), want %q", v1, v2, want)
		}
	}

	if parentCalls.Load() != 1 {
		t.Fatalf("expected parent source to compute once across children, got %d", parentCalls.Load())
	}
	if childCalls.Load() != 2 {
		t.Fatalf("expected child source to compute once per child scope, got %d", childCalls.Load())
	}
}

type otherIfaceScope interface {
	scope.Scope
	OtherID() string
}

func (c concreteIfaceScope) OtherID() string { return "other:" + c.id }

func TestPolymorphicInterfaceScopesShareConcreteCache(t *testing.T) {
	var ifaceCalls, otherCalls, concreteCalls atomic.Int32

	ifaceSrc := scope.Memoize(func(ctx context.Context, s ifaceScope) (string, error) {
		ifaceCalls.Add(1)
		return "iface:" + s.ID(), nil
	})
	otherSrc := scope.Memoize(func(ctx context.Context, s otherIfaceScope) (string, error) {
		otherCalls.Add(1)
		return s.OtherID(), nil
	})
	concreteSrc := scope.Memoize(func(ctx context.Context, s concreteIfaceScope) (string, error) {
		concreteCalls.Add(1)
		return "concrete:" + s.id, nil
	})

	// Enter ONLY once (even through a polymorphic interface variable)—all
	// interfaces and concrete sources share the underlying concrete type's cache.
	s := concreteIfaceScope{id: "42"}
	var asIface ifaceScope = s
	ctx := scope.Enter(t.Context(), asIface)

	for range 3 {
		if got, err := ifaceSrc(ctx, s); err != nil || got != "iface:42" {
			t.Fatalf("ifaceSrc got (%q, %v)", got, err)
		}
		if got, err := otherSrc(ctx, s); err != nil || got != "other:42" {
			t.Fatalf("otherSrc got (%q, %v)", got, err)
		}
		if got, err := concreteSrc(ctx, s); err != nil || got != "concrete:42" {
			t.Fatalf("concreteSrc got (%q, %v)", got, err)
		}
	}

	if ifaceCalls.Load() != 1 || otherCalls.Load() != 1 || concreteCalls.Load() != 1 {
		t.Fatalf("expected 1 compute each, got iface=%d other=%d concrete=%d",
			ifaceCalls.Load(), otherCalls.Load(), concreteCalls.Load())
	}
}

func TestEnterNilScopeIsNoop(t *testing.T) {
	src := scope.Memoize(func(_ context.Context, s ifaceScope) (string, error) {
		return s.ID(), nil
	})
	var nilIface ifaceScope
	ctx := scope.Enter(t.Context(), nilIface)
	if _, err := src(ctx, nilIface); !errors.Is(err, scope.ErrScopeNotEntered) {
		t.Fatalf("got err %v, want ErrScopeNotEntered", err)
	}
}

type asyncScope struct{ raw string }

func (asyncScope) ThisIsAScope(source.ScopeMarker) {}
func (a asyncScope) ID() string                    { return "" }

func TestDispatchRoutesByConcreteScope(t *testing.T) {
	var asyncCalls atomic.Int32
	asyncAdapter := scope.Memoize(func(_ context.Context, s asyncScope) (string, error) {
		asyncCalls.Add(1)
		return "async:" + s.raw, nil
	})

	directCase, err := scope.For[ifaceScope](func(_ context.Context, s concreteIfaceScope) (string, error) {
		return "direct:" + s.id, nil
	})
	if err != nil {
		t.Fatalf("scope.For direct: %v", err)
	}
	asyncCase, err := scope.For[ifaceScope](asyncAdapter)
	if err != nil {
		t.Fatalf("scope.For async: %v", err)
	}
	if got := asyncCase.ConcreteType(); got != reflect.TypeFor[asyncScope]() {
		t.Fatalf("ConcreteType() = %v, want %v", got, reflect.TypeFor[asyncScope]())
	}
	var zeroCase scope.Case[ifaceScope, string]
	if got := zeroCase.ConcreteType(); got != nil {
		t.Fatalf("zero Case.ConcreteType() = %v, want nil", got)
	}
	dispatched, err := scope.Dispatch(directCase, asyncCase)
	if err != nil {
		t.Fatalf("scope.Dispatch: %v", err)
	}

	// Concrete scope routes directly to its case without touching asyncAdapter.
	directS := concreteIfaceScope{id: "7"}
	directCtx := scope.Enter(t.Context(), directS)
	if got, err := dispatched(directCtx, directS); err != nil || got != "direct:7" {
		t.Fatalf("direct got (%q, %v), want (direct:7, nil)", got, err)
	}
	if asyncCalls.Load() != 0 {
		t.Fatalf("expected asyncAdapter not called for direct scope, got %d", asyncCalls.Load())
	}

	// Async concrete scope routes lazily to asyncAdapter and memoizes on asyncScope's cache.
	asyncS := asyncScope{raw: "sha99"}
	asyncCtx := scope.Enter(t.Context(), asyncS)
	for range 2 {
		if got, err := dispatched(asyncCtx, asyncS); err != nil || got != "async:sha99" {
			t.Fatalf("async got (%q, %v), want (async:sha99, nil)", got, err)
		}
	}
	if asyncCalls.Load() != 1 {
		t.Fatalf("expected 1 memoized async compute, got %d", asyncCalls.Load())
	}
}

func TestDispatchReturnsErrUnhandledScope(t *testing.T) {
	dispatched, err := scope.Dispatch[ifaceScope, string]()
	if err != nil {
		t.Fatalf("scope.Dispatch: %v", err)
	}
	_, err = dispatched(t.Context(), concreteIfaceScope{id: "1"})
	if !errors.Is(err, scope.ErrUnhandledScope) {
		t.Fatalf("got err %v, want ErrUnhandledScope", err)
	}
	var nilIface ifaceScope
	if _, err := dispatched(t.Context(), nilIface); !errors.Is(err, scope.ErrUnhandledScope) {
		t.Fatalf("nil iface got err %v, want ErrUnhandledScope", err)
	}
}

func TestForAndDispatchValidationErrors(t *testing.T) {
	if _, err := scope.For[ifaceScope, asyncScope, string](nil); err == nil {
		t.Fatal("expected error for nil source")
	}
	if _, err := scope.For[ifaceScope](source.Const[ifaceScope]("x")); err == nil {
		t.Fatal("expected error when Concrete is an interface")
	}
	if _, err := scope.For[concreteIfaceScope](source.Const[asyncScope]("x")); err == nil {
		t.Fatal("expected error when Iface is not an interface")
	}
	if _, err := scope.For[ifaceScope](source.Const[parentScope]("x")); err == nil {
		t.Fatal("expected error when Concrete does not implement Iface")
	}

	if _, err := scope.Dispatch(scope.Case[ifaceScope, string]{}); err == nil {
		t.Fatal("expected error for zero-valued Case")
	}

	c1, err := scope.For[ifaceScope](source.Const[asyncScope]("a"))
	if err != nil {
		t.Fatalf("For c1: %v", err)
	}
	c2, err := scope.For[ifaceScope](source.Const[asyncScope]("b"))
	if err != nil {
		t.Fatalf("For c2: %v", err)
	}
	if _, err := scope.Dispatch(c1, c2); err == nil {
		t.Fatal("expected error for duplicate Case")
	}
}

func TestScopeNotEnteredFailsFast(t *testing.T) {
	src := scope.Memoize(func(ctx context.Context, s parentScope) (int, error) {
		return 1, nil
	})
	_, err := src(t.Context(), parentScope{})
	if !errors.Is(err, scope.ErrScopeNotEntered) {
		t.Fatalf("err = %v, want ErrScopeNotEntered", err)
	}
}

type addModule struct {
	Base  source.Source[parentScope, int]
	Calls *atomic.Int32
}

func (m addModule) produce(ctx context.Context, s parentScope) (int, error) {
	m.Calls.Add(1)
	v, err := m.Base(ctx, s)
	if err != nil {
		return 0, err
	}
	return v + 10, nil
}

func TestScopedBindsModuleProduceMethod(t *testing.T) {
	var calls atomic.Int32
	ctor := scope.Scoped(addModule.produce)
	src := ctor(addModule{
		Base:  source.Const[parentScope](5),
		Calls: &calls,
	})

	s := parentScope{}
	ctx := scope.Enter(t.Context(), s)
	v1, err := src(ctx, s)
	if err != nil || v1 != 15 {
		t.Fatalf("first call got (%d, %v), want (15, nil)", v1, err)
	}
	v2, err := src(ctx, s)
	if err != nil || v2 != 15 {
		t.Fatalf("second call got (%d, %v), want (15, nil)", v2, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 compute via Scoped memoization, got %d", calls.Load())
	}
}

func TestMapEntersIsolatedChildScopesAndSharesParent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var parentCalls atomic.Int32
		var childCalls atomic.Int32

		parentSrc := scope.Memoize(func(_ context.Context, p parentScope) (string, error) {
			parentCalls.Add(1)
			time.Sleep(10 * time.Millisecond)
			return "parent:" + p.id, nil
		})
		childSrc := scope.Memoize(func(ctx context.Context, c childScope) (string, error) {
			childCalls.Add(1)
			pv, err := parentSrc(ctx, c.parent)
			if err != nil {
				return "", err
			}
			return pv + "/" + c.item, nil
		})

		p := parentScope{id: "rel-1"}
		parentCtx := scope.Enter(t.Context(), p)
		items := []string{"a", "b", "c"}

		got, err := scope.Map(parentCtx, items, func(item string) childScope {
			return childScope{parent: p, item: item}
		}, childSrc)
		if err != nil {
			t.Fatalf("Map: %v", err)
		}
		want := []string{"parent:rel-1/a", "parent:rel-1/b", "parent:rel-1/c"}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
		if parentCalls.Load() != 1 {
			t.Fatalf("expected 1 parent compute across all children, got %d", parentCalls.Load())
		}
		if childCalls.Load() != 3 {
			t.Fatalf("expected 3 child computes, got %d", childCalls.Load())
		}
	})
}

func TestMapEmptySliceReturnsNil(t *testing.T) {
	got, err := scope.Map(t.Context(), []string(nil), func(s string) childScope {
		return childScope{item: s}
	}, source.Const[childScope]("x"))
	if err != nil || got != nil {
		t.Fatalf("got (%v, %v), want (nil, nil)", got, err)
	}
}

func TestSyncFastPathRunsOnCallerGoroutine(t *testing.T) {
	var sawTestFrame bool
	src := scope.Memoize(func(_ context.Context, s parentScope) (string, error) {
		pcs := make([]uintptr, 32)
		n := runtime.Callers(1, pcs)
		frames := runtime.CallersFrames(pcs[:n])
		for {
			f, more := frames.Next()
			if strings.Contains(f.Function, "TestSyncFastPathRunsOnCallerGoroutine") {
				sawTestFrame = true
				break
			}
			if !more {
				break
			}
		}
		return "sync:" + s.id, nil
	})

	s := parentScope{id: "1"}
	ctx := scope.Enter(t.Context(), s)
	got, err := src(ctx, s)
	if err != nil || got != "sync:1" {
		t.Fatalf("got (%q, %v), want (sync:1, nil)", got, err)
	}
	if !sawTestFrame {
		t.Fatal("expected memoized source to run synchronously on caller goroutine when callerCtx shares rootCtx.Done()")
	}
}

func TestSyncFastPathPanicUnwindsDirectlyAndUnblocksWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		started := make(chan struct{}, 1)
		var calls atomic.Int32

		src := scope.Memoize(func(_ context.Context, _ parentScope) (string, error) {
			if calls.Add(1) == 1 {
				started <- struct{}{}
				<-gate
				panic("sync-boom")
			}
			return "recovered-after-evict", nil
		})

		s := parentScope{}
		ctx := scope.Enter(t.Context(), s)
		leaderPanic := make(chan any, 1)
		waiterPanic := make(chan any, 1)

		go func() {
			defer func() { leaderPanic <- recover() }()
			_, _ = src(ctx, s)
		}()
		<-started
		go func() {
			defer func() { waiterPanic <- recover() }()
			_, _ = src(ctx, s)
		}()
		synctest.Wait()
		close(gate)

		if r := <-leaderPanic; r != "sync-boom" {
			t.Fatalf("leader panic = %v, want sync-boom", r)
		}
		if r := <-waiterPanic; r == nil || !strings.Contains(fmt.Sprint(r), "TestSyncFastPathPanicUnwindsDirectlyAndUnblocksWaiters") {
			t.Fatalf("waiter panic = %v, want captured stack trace", r)
		}

		// Evicted after panic so a subsequent call retries cleanly.
		got, err := src(ctx, s)
		if err != nil || got != "recovered-after-evict" {
			t.Fatalf("retry got (%q, %v), want (recovered-after-evict, nil)", got, err)
		}
	})
}

func TestDetachedPathPanicPreservesOriginalStack(t *testing.T) {
	src := scope.Memoize(func(_ context.Context, _ parentScope) (string, error) {
		panic("detached-boom")
	})

	s := parentScope{}
	rootCtx := scope.Enter(t.Context(), s)
	childCtx, cancel := context.WithCancel(rootCtx)
	defer cancel()

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = src(childCtx, s)
	}()

	msg := fmt.Sprint(recovered)
	if !strings.Contains(msg, "detached-boom") || !strings.Contains(msg, "original goroutine stack:") {
		t.Fatalf("expected panic with original goroutine stack, got %q", msg)
	}
}

func TestEnteredCache(t *testing.T) {
	if _, err := scope.EnteredCache(t.Context(), parentScope{}); !errors.Is(err, scope.ErrScopeNotEntered) {
		t.Fatalf("got err %v, want ErrScopeNotEntered", err)
	}

	ctx1 := scope.Enter(t.Context(), parentScope{})
	h1a, err := scope.EnteredCache(ctx1, parentScope{id: "a"})
	if err != nil {
		t.Fatalf("EnteredCache ctx1: %v", err)
	}
	h1b, err := scope.EnteredCache(ctx1, parentScope{id: "b"})
	if err != nil {
		t.Fatalf("EnteredCache ctx1 second call: %v", err)
	}
	if h1a != h1b {
		t.Fatalf("expected same cache handle within one Enter, got %v != %v", h1a, h1b)
	}

	ctx2 := scope.Enter(t.Context(), parentScope{})
	h2, err := scope.EnteredCache(ctx2, parentScope{id: "a"})
	if err != nil {
		t.Fatalf("EnteredCache ctx2: %v", err)
	}
	if h1a == h2 {
		t.Fatal("expected distinct cache handles across separate Enter calls")
	}

	var nilIface ifaceScope
	if _, err := scope.EnteredCache(ctx1, nilIface); !errors.Is(err, scope.ErrScopeNotEntered) {
		t.Fatalf("nil interface scope got err %v, want ErrScopeNotEntered", err)
	}
}

type keyedEntityScope struct{ id string }

func (keyedEntityScope) ThisIsAScope(source.ScopeMarker) {}
func (k keyedEntityScope) ID() string                    { return k.id }

func TestEnterKeyed_coalescesSameKeyAndIsolatesDistinctKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			mu      sync.Mutex
			counts  = make(map[string]int)
			gate    = make(chan struct{})
			started = make(chan struct{}, 4)
		)
		concreteSrc := scope.Memoize(func(_ context.Context, s keyedEntityScope) (string, error) {
			mu.Lock()
			counts[s.id]++
			mu.Unlock()
			started <- struct{}{}
			<-gate
			return "entity:" + s.id, nil
		}, scope.WithName("keyedEntity"))

		// Also verify polymorphic interface sources share the same per-key cache.
		var ifaceCalls atomic.Int32
		ifaceSrc := scope.Memoize(func(_ context.Context, s ifaceScope) (string, error) {
			ifaceCalls.Add(1)
			return "iface:" + s.ID(), nil
		}, scope.WithName("keyedIface"))

		ctx := scope.EnterKeyed[keyedEntityScope](t.Context())

		keys := []string{"api@v1", "api@v1", "web@v1", "api@v1", "web@v1"}
		got := make([]string, len(keys))
		errs := make([]error, len(keys))
		var wg sync.WaitGroup
		for i, k := range keys {
			wg.Go(func() {
				got[i], errs[i] = concreteSrc(ctx, keyedEntityScope{id: k})
			})
		}

		// Both distinct keys start concurrently while duplicate waiters coalesce.
		<-started
		<-started
		synctest.Wait()
		close(gate)
		wg.Wait()

		for i, k := range keys {
			if errs[i] != nil || got[i] != "entity:"+k {
				t.Fatalf("worker %d (%s) got (%q, %v), want (entity:%s, nil)", i, k, got[i], errs[i], k)
			}
		}
		mu.Lock()
		apiCount, webCount := counts["api@v1"], counts["web@v1"]
		mu.Unlock()
		if apiCount != 1 || webCount != 1 {
			t.Fatalf("expected 1 compute per unique key, got api@v1=%d web@v1=%d", apiCount, webCount)
		}

		// Polymorphic interface calls partition by key too.
		for range 2 {
			if v, err := ifaceSrc(ctx, keyedEntityScope{id: "api@v1"}); err != nil || v != "iface:api@v1" {
				t.Fatalf("iface api@v1 = (%q, %v)", v, err)
			}
			if v, err := ifaceSrc(ctx, keyedEntityScope{id: "web@v1"}); err != nil || v != "iface:web@v1" {
				t.Fatalf("iface web@v1 = (%q, %v)", v, err)
			}
		}
		if ifaceCalls.Load() != 2 {
			t.Fatalf("expected 2 polymorphic computes (1 per unique key), got %d", ifaceCalls.Load())
		}
	})
}

func TestEnterKeyed_enteredCacheAndShadowing(t *testing.T) {
	if _, err := scope.EnteredCache(t.Context(), keyedEntityScope{id: "a"}); !errors.Is(err, scope.ErrScopeNotEntered) {
		t.Fatalf("not entered err = %v, want ErrScopeNotEntered", err)
	}

	outerCtx := scope.EnterKeyed[keyedEntityScope](t.Context())
	ha1, err := scope.EnteredCache(outerCtx, keyedEntityScope{id: "a"})
	if err != nil {
		t.Fatalf("EnteredCache a1: %v", err)
	}
	ha2, err := scope.EnteredCache(outerCtx, keyedEntityScope{id: "a"})
	if err != nil {
		t.Fatalf("EnteredCache a2: %v", err)
	}
	hb, err := scope.EnteredCache(outerCtx, keyedEntityScope{id: "b"})
	if err != nil {
		t.Fatalf("EnteredCache b: %v", err)
	}
	if ha1 != ha2 {
		t.Fatal("expected identical cache handle for same key in same EnterKeyed pool")
	}
	if ha1 == hb {
		t.Fatal("expected distinct cache handles for different keys in EnterKeyed pool")
	}

	innerCtx := scope.EnterKeyed[keyedEntityScope](outerCtx)
	haInner, err := scope.EnteredCache(innerCtx, keyedEntityScope{id: "a"})
	if err != nil {
		t.Fatalf("EnteredCache inner a: %v", err)
	}
	if haInner == ha1 {
		t.Fatal("expected inner EnterKeyed pool to shadow outer pool")
	}
}

type badNestedInterfaceHolder struct {
	Inner ifaceScope
}

type badStructWithInterfaceField struct {
	Parent ifaceScope
	ID     string
}

func (badStructWithInterfaceField) ThisIsAScope(source.ScopeMarker) {}

type badStructWithNestedInterface struct {
	Holder badNestedInterfaceHolder
}

func (badStructWithNestedInterface) ThisIsAScope(source.ScopeMarker) {}

type badStructWithInterfaceArray struct {
	Items [2]ifaceScope
}

func (badStructWithInterfaceArray) ThisIsAScope(source.ScopeMarker) {}

func TestEnterKeyed_panicsOnInterfaceOrInterfaceContainingScope(t *testing.T) {
	cases := []struct {
		name    string
		run     func()
		wantSub string
	}{
		{
			name:    "interface scope type",
			run:     func() { _ = scope.EnterKeyed[ifaceScope](t.Context()) },
			wantSub: "must be a concrete scope type",
		},
		{
			name:    "direct interface field",
			run:     func() { _ = scope.EnterKeyed[badStructWithInterfaceField](t.Context()) },
			wantSub: "contains interface field Parent",
		},
		{
			name:    "nested struct interface field",
			run:     func() { _ = scope.EnterKeyed[badStructWithNestedInterface](t.Context()) },
			wantSub: "contains interface field Holder.Inner",
		},
		{
			name:    "array of interface field",
			run:     func() { _ = scope.EnterKeyed[badStructWithInterfaceArray](t.Context()) },
			wantSub: "contains interface field Items",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				tc.run()
			}()
			if recovered == nil {
				t.Fatalf("expected panic containing %q, got none", tc.wantSub)
			}
			if !strings.Contains(fmt.Sprint(recovered), tc.wantSub) {
				t.Fatalf("panic = %q, want substring %q", fmt.Sprint(recovered), tc.wantSub)
			}
		})
	}
}

func TestActiveScopesAndErrScopeNotEntered(t *testing.T) {
	if got := scope.ActiveScopes(nil); got != nil {
		t.Fatalf("ActiveScopes(nil) = %v, want nil", got)
	}
	if got := scope.ActiveScopes(t.Context()); got != nil {
		t.Fatalf("ActiveScopes(empty) = %v, want nil", got)
	}

	// Unentered error with no active scopes reports "(active: none)".
	if _, err := scope.EnteredCache(t.Context(), parentScope{id: "p"}); !errors.Is(err, scope.ErrScopeNotEntered) || !strings.Contains(err.Error(), "active: none") {
		t.Fatalf("empty ctx err = %v, want ErrScopeNotEntered with active: none", err)
	}

	ctx := scope.Enter(t.Context(), parentScope{id: "p"})
	ctx = scope.EnterKeyed[keyedEntityScope](ctx)
	ctx = scope.Enter(ctx, childScope{})

	want := []string{
		"scope_test.parentScope",
		"scope_test.keyedEntityScope (keyed)",
		"scope_test.childScope",
	}
	got := scope.ActiveScopes(ctx)
	if len(got) != len(want) {
		t.Fatalf("ActiveScopes = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ActiveScopes[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}

	// Unentered error lists active scopes in outermost-to-innermost order.
	_, err := scope.EnteredCache(ctx, asyncScope{raw: "x"})
	if !errors.Is(err, scope.ErrScopeNotEntered) {
		t.Fatalf("err = %v, want ErrScopeNotEntered", err)
	}
	wantSub := "active: [scope_test.parentScope, scope_test.keyedEntityScope (keyed), scope_test.childScope]"
	if !strings.Contains(err.Error(), wantSub) {
		t.Fatalf("err = %q, want substring %q", err.Error(), wantSub)
	}
}
