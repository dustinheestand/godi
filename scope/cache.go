package scope

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dustinheestand/godi/source"
)

// ErrScopeNotEntered is returned when a memoized source.Source[S, T] is
// invoked without first entering the scope's concrete type on context.Context
// via Enter.
var ErrScopeNotEntered = errors.New("scope not entered on context")

// scopeCacheKey keys a scope cache by the concrete reflect.Type of a scope
// value. Because memoized sources look up reflect.TypeOf(s) at call time,
// entering a concrete scope via Enter[PromoteScope](ctx) automatically serves
// all sources defined over any polymorphic scope interface PromoteScope
// implements (such as GateScope or AuthorScope).
type scopeCacheKey struct {
	typ reflect.Type
}

type activeScopeKey struct{}

type activeScopeNode struct {
	name   string
	keyed  bool
	parent *activeScopeNode
}

func pushActiveScope(ctx context.Context, name string, keyed bool) context.Context {
	prev, _ := ctx.Value(activeScopeKey{}).(*activeScopeNode)
	return context.WithValue(ctx, activeScopeKey{}, &activeScopeNode{
		name:   name,
		keyed:  keyed,
		parent: prev,
	})
}

// ActiveScopes returns the names of all scopes currently entered on ctx in
// outermost-to-innermost order, or nil if ctx is nil or has no entered scopes.
// Value-keyed scope pools entered via EnterKeyed are suffixed with " (keyed)".
//
// Intended for debugging, logging, and diagnostics; ErrScopeNotEntered errors
// also include ActiveScopes automatically.
func ActiveScopes(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	head, _ := ctx.Value(activeScopeKey{}).(*activeScopeNode)
	if head == nil {
		return nil
	}
	var rev []string
	for n := head; n != nil; n = n.parent {
		label := n.name
		if n.keyed {
			label += " (keyed)"
		}
		rev = append(rev, label)
	}
	slices.Reverse(rev)
	return rev
}

// Enter attaches a fresh memoization cache to ctx keyed by s's concrete
// runtime type. Only s's dynamic type is inspected; its field values are
// ignored.
//
// Caches are keyed by concrete scope type:
//   - Passing a scope value held in a polymorphic interface (such as GateScope
//     or AuthorScope) extracts its underlying concrete type automatically.
//   - Any source defined over a polymorphic interface that s's concrete type
//     implements shares this cache—you only call Enter once per concrete scope.
//   - Calling Enter(ctx, child) on a context that already has a parent scope
//     entered gives child an isolated cache while preserving the parent's cache.
//   - Calling Enter again with the same concrete scope type on a derived
//     context shadows the outer cache with a fresh empty cache.
//   - If s is nil, Enter returns ctx unchanged (subsequent memoized lookups
//     return ErrScopeNotEntered).
//
// Enter captures ctx as the scope's root lifetime context: cancelling ctx
// cancels all in-flight singleflight computations owned by this scope.
//
// For comparable entity scopes whose cache should be partitioned by scope value
// within a request lifetime (deduplicating repeated lookups for the same key
// across sibling or nested scopes), see EnterKeyed.
func Enter(ctx context.Context, s Scope) context.Context {
	t := reflect.TypeOf(s)
	if t == nil {
		return ctx
	}
	return enterType(ctx, t)
}

// EnterKeyed attaches a request-scoped, value-keyed memoization pool to ctx
// for comparable concrete scope type S.
//
// Unlike Enter—which creates one cache per concrete type—EnterKeyed partitions
// caches by the value of S within ctx's lifetime:
//   - Repeated or concurrent calls with equal S values (for example, the same
//     ArtifactEntityScope{ID: "api@v1"} across multiple deployments, or
//     AuthorEntityScope{Handle: "bob"} across multiple policies) coalesce onto
//     a single singleflight cache entry.
//   - Distinct S values receive isolated caches and run concurrently without
//     blocking one another.
//   - Polymorphic sources defined over any interface that S implements share
//     the same per-key cache automatically.
//   - All per-key caches inherit ctx as their root lifetime context and are
//     garbage-collected when ctx ends (zero global state).
//   - Calling EnterKeyed[S] (or Enter with S) on a derived context shadows any
//     outer pool or cache for S.
//
// S must be a concrete comparable scope type containing no interface fields
// (Go allows interface fields in comparable structs, which would panic at
// runtime if populated with a non-comparable concrete type). Passing an
// interface type or a struct/array containing an interface field panics
// immediately.
func EnterKeyed[S interface {
	Scope
	comparable
}](ctx context.Context) context.Context {
	t := reflect.TypeFor[S]()
	if err := validateKeyedScopeType(t); err != nil {
		panic(err)
	}
	name := t.String()
	p := &keyedScopePool[S]{
		scopeName: name,
		rootCtx:   ctx,
		caches:    make(map[S]*scopeCache),
	}
	ctx = pushActiveScope(ctx, name, true)
	return context.WithValue(ctx, scopeCacheKey{typ: t}, scopePool(p))
}

func validateKeyedScopeType(t reflect.Type) error {
	if t.Kind() == reflect.Interface {
		return fmt.Errorf("scope.EnterKeyed: %s must be a concrete scope type, not an interface", t)
	}
	if field, ok := findInterfaceField(t); ok {
		return fmt.Errorf("scope.EnterKeyed: %s contains interface field %s (keyed scopes must hold only concrete comparable value fields)", t, field)
	}
	return nil
}

func findInterfaceField(t reflect.Type) (string, bool) {
	switch t.Kind() {
	case reflect.Interface:
		return t.String(), true
	case reflect.Array:
		return findInterfaceField(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			if f.Type.Kind() == reflect.Interface {
				return f.Name, true
			}
			if sub, ok := findInterfaceField(f.Type); ok {
				return f.Name + "." + sub, true
			}
		}
	}
	return "", false
}

type scopePool interface {
	cacheFor(s Scope) *scopeCache
}

type keyedScopePool[S interface {
	Scope
	comparable
}] struct {
	scopeName string
	rootCtx   context.Context

	mu     sync.Mutex
	caches map[S]*scopeCache
}

func (p *keyedScopePool[S]) cacheFor(s Scope) *scopeCache {
	key := s.(S)
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.caches[key]; ok {
		return c
	}
	c := &scopeCache{
		scopeName: p.scopeName,
		rootCtx:   p.rootCtx,
		flights:   make(map[*int]*flight),
	}
	p.caches[key] = c
	return c
}

func enterType(ctx context.Context, t reflect.Type) context.Context {
	name := t.String()
	c := &scopeCache{
		scopeName: name,
		rootCtx:   ctx,
		flights:   make(map[*int]*flight),
	}
	ctx = pushActiveScope(ctx, name, false)
	return context.WithValue(ctx, scopeCacheKey{typ: t}, c)
}

// EnteredCache returns an opaque comparable handle identifying the active scope
// cache entered on ctx for s's concrete runtime type, or an error wrapping
// ErrScopeNotEntered if Enter was not called for that concrete type.
//
// Each call to Enter allocates a distinct handle, allowing test helpers such as
// fakesource.ProducingEntries to verify both scope entry and per-child cache
// isolation without wrapping fakes in Memoize.
func EnteredCache[S Scope](ctx context.Context, s S) (any, error) {
	c, err := lookupCache(ctx, s)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func lookupCache[S Scope](ctx context.Context, s S) (*scopeCache, error) {
	t := reflect.TypeOf(s)
	if t == nil {
		return nil, fmt.Errorf("%w: <nil> %s", ErrScopeNotEntered, reflect.TypeFor[S]())
	}
	switch v := ctx.Value(scopeCacheKey{typ: t}).(type) {
	case *scopeCache:
		if v != nil {
			return v, nil
		}
	case scopePool:
		if v != nil {
			return v.cacheFor(s), nil
		}
	}
	if active := ActiveScopes(ctx); len(active) > 0 {
		return nil, fmt.Errorf("%w: %s (active: [%s])", ErrScopeNotEntered, t, strings.Join(active, ", "))
	}
	return nil, fmt.Errorf("%w: %s (active: none)", ErrScopeNotEntered, t)
}

type scopeCache struct {
	scopeName string
	rootCtx   context.Context

	mu      sync.Mutex
	flights map[*int]*flight
}

type flight struct {
	done     chan struct{}
	cancel   context.CancelFunc
	waiters  int
	finished bool

	val      any
	err      error
	panicked bool
	panicVal any
}

type panicWithStack struct {
	val   any
	stack []byte
}

func (p panicWithStack) String() string {
	return fmt.Sprintf("%v\n\noriginal goroutine stack:\n%s", p.val, p.stack)
}

func memoizeSource[S Scope, T any](raw source.Source[S, T], cfg config) source.Source[S, T] {
	// Unique closure-allocated key guarantees zero collisions across nodes,
	// even if multiple nodes produce the same Go type (e.g. plugin groups) or
	// share the same concrete scope cache through different interfaces.
	key := new(int)
	return func(ctx context.Context, s S) (T, error) {
		var zero T
		c, err := lookupCache(ctx, s)
		if err != nil {
			return zero, err
		}
		return doSingleflight(ctx, c, key, cfg, func(runCtx context.Context) (T, error) {
			return raw(runCtx, s)
		})
	}
}

func doSingleflight[T any](
	callerCtx context.Context,
	c *scopeCache,
	key *int,
	cfg config,
	fn func(context.Context) (T, error),
) (T, error) {
	var zero T
	start := time.Now()
	tracer := tracerFromContext(callerCtx)

	if err := callerCtx.Err(); err != nil {
		return zero, err
	}

	c.mu.Lock()
	if f, exists := c.flights[key]; exists {
		if f.finished {
			c.mu.Unlock()
			if tracer != nil {
				tracer.Record(Event{
					Node:     cfg.name,
					Scope:    c.scopeName,
					Hit:      true,
					Duration: time.Since(start),
					Err:      f.err,
				})
			}
			if f.panicked {
				panic(f.panicVal)
			}
			if f.err != nil {
				return zero, f.err
			}
			return f.val.(T), nil
		}

		// Join an in-flight computation.
		f.waiters++
		c.mu.Unlock()
		return waitOnFlight[T](callerCtx, c, key, f, cfg, tracer, start, true)
	}

	// Fast path: when callerCtx shares the exact same cancellation channel as
	// c.rootCtx, this caller cannot cancel independently of the scope, so we run
	// fn synchronously on the caller's own goroutine—avoiding an extra goroutine
	// hop and preserving direct stack traces for debugging. Concurrent callers
	// that arrive mid-flight still coalesce on f.done.
	if callerCtx.Done() == c.rootCtx.Done() {
		f := &flight{
			done:    make(chan struct{}),
			waiters: 1,
		}
		c.flights[key] = f
		c.mu.Unlock()
		return runSyncFlight(callerCtx, c, key, f, cfg, tracer, start, fn)
	}

	// Detached singleflight path: callerCtx has its own independent cancellation
	// (e.g. a source.Group child context or caller-specific timeout), so run fn
	// on a detached goroutine rooted in c.rootCtx so this caller can unblock
	// early without poisoning other waiters.
	flightCtx, flightCancel := context.WithCancel(scopeRunContext{
		rootCtx:   c.rootCtx,
		callerCtx: callerCtx,
	})
	f := &flight{
		done:    make(chan struct{}),
		cancel:  flightCancel,
		waiters: 1,
	}
	c.flights[key] = f
	c.mu.Unlock()

	go func() {
		defer flightCancel()
		var (
			val      T
			err      error
			panicked bool
			panicVal any
		)
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
					panicVal = panicWithStack{val: r, stack: debug.Stack()}
				}
			}()
			val, err = fn(flightCtx)
		}()

		c.mu.Lock()
		f.val = val
		f.err = err
		f.panicked = panicked
		f.panicVal = panicVal
		f.finished = true
		if panicked || (err != nil && !cfg.errorCachePolicy(err)) {
			// Only evict if this flight is still the active entry for key.
			if c.flights[key] == f {
				delete(c.flights, key)
			}
		}
		close(f.done)
		c.mu.Unlock()
	}()

	return waitOnFlight[T](callerCtx, c, key, f, cfg, tracer, start, false)
}

func runSyncFlight[T any](
	callerCtx context.Context,
	c *scopeCache,
	key *int,
	f *flight,
	cfg config,
	tracer Tracer,
	start time.Time,
	fn func(context.Context) (T, error),
) (T, error) {
	completed := false
	defer func() {
		if !completed {
			// Let the leader's original panic unwind untouched with its full
			// stack trace, while unblocking any coalesced waiters and evicting
			// the cache entry for retry.
			stack := debug.Stack()
			c.mu.Lock()
			f.panicked = true
			f.panicVal = panicWithStack{val: "singleflight computation panicked", stack: stack}
			f.finished = true
			if c.flights[key] == f {
				delete(c.flights, key)
			}
			close(f.done)
			c.mu.Unlock()
		}
	}()

	val, err := fn(callerCtx)
	completed = true

	c.mu.Lock()
	f.val = val
	f.err = err
	f.finished = true
	if err != nil && !cfg.errorCachePolicy(err) {
		if c.flights[key] == f {
			delete(c.flights, key)
		}
	}
	close(f.done)
	c.mu.Unlock()

	if tracer != nil {
		tracer.Record(Event{
			Node:     cfg.name,
			Scope:    c.scopeName,
			Hit:      false,
			Duration: time.Since(start),
			Err:      err,
		})
	}
	return val, err
}

func waitOnFlight[T any](
	callerCtx context.Context,
	c *scopeCache,
	key *int,
	f *flight,
	cfg config,
	tracer Tracer,
	start time.Time,
	coalesced bool,
) (T, error) {
	var zero T
	select {
	case <-f.done:
		if tracer != nil {
			tracer.Record(Event{
				Node:      cfg.name,
				Scope:     c.scopeName,
				Hit:       coalesced,
				Coalesced: coalesced,
				Duration:  time.Since(start),
				Err:       f.err,
			})
		}
		if f.panicked {
			panic(f.panicVal)
		}
		if f.err != nil {
			return zero, f.err
		}
		return f.val.(T), nil

	case <-callerCtx.Done():
		err := callerCtx.Err()
		c.mu.Lock()
		f.waiters--
		if f.waiters == 0 && !f.finished {
			if c.flights[key] == f {
				delete(c.flights, key)
			}
			if f.cancel != nil {
				f.cancel()
			}
		}
		c.mu.Unlock()

		if tracer != nil {
			tracer.Record(Event{
				Node:      cfg.name,
				Scope:     c.scopeName,
				Hit:       coalesced,
				Coalesced: coalesced,
				Duration:  time.Since(start),
				Err:       err,
			})
		}
		return zero, err
	}
}

// scopeRunContext combines the lifetime (Deadline/Done/Err) of the scope's root
// context with the Value chain of callerCtx. Individual callers can still abort
// via their own context without prematurely cancelling a shared singleflight
// computation unless all active waiters cancel.
type scopeRunContext struct {
	rootCtx   context.Context
	callerCtx context.Context
}

func (c scopeRunContext) Deadline() (time.Time, bool) { return c.rootCtx.Deadline() }
func (c scopeRunContext) Done() <-chan struct{}       { return c.rootCtx.Done() }
func (c scopeRunContext) Err() error                  { return c.rootCtx.Err() }
func (c scopeRunContext) Value(key any) any           { return c.callerCtx.Value(key) }
