package source

import (
	"context"
	"sync"
)

// Group runs any number of independent sources concurrently—including across
// different scopes (via Source.Fetch and Sources.Fetch), Ambient sources (via
// Ambient.Fetch), and ad-hoc closures (via FetchFunc)—and cancels sibling
// goroutines on the first non-nil error.
//
// A Group is single-use: callers must not schedule additional work on g after
// calling Wait.
//
// Typical usage inside a module's produce method:
//
//	var (
//	    art      ArtifactRecord
//	    env      Environment
//	    trust    TrustLevel
//	    now      time.Time
//	    verdicts []PolicyVerdict
//	)
//	g := source.NewGroup(ctx)
//	m.Artifact.Fetch(g, s, &art)
//	m.Env.Fetch(g, s.Parent, &env)
//	m.Trust.Fetch(g, s.Parent, &trust)
//	m.Now.Fetch(g, &now)
//	m.Policies.Fetch(g, s, &verdicts)
//	if err := g.Wait(); err != nil {
//	    return PolicyVerdict{}, err
//	}
//	// Read art, env, trust, now, verdicts directly—zero pointer dereferences.
type Group struct {
	ctx    context.Context
	cancel context.CancelFunc

	wg       sync.WaitGroup
	mu       sync.Mutex
	firstErr error
}

// NewGroup creates a Group whose goroutines receive a child context derived
// from ctx. That context is cancelled as soon as any scheduled call returns a
// non-nil error or when Wait returns.
func NewGroup(ctx context.Context) *Group {
	gctx, cancel := context.WithCancel(ctx)
	return &Group{ctx: gctx, cancel: cancel}
}

func (g *Group) recordErr(err error) {
	if err == nil {
		return
	}
	g.mu.Lock()
	if g.firstErr == nil {
		g.firstErr = err
		g.cancel()
	}
	g.mu.Unlock()
}

// Wait blocks until all goroutines scheduled on g have completed, releases the
// group's context resources, and returns the first non-nil error (if any).
func (g *Group) Wait() error {
	g.wg.Wait()
	g.cancel()
	return g.firstErr
}

// Fetch schedules src(g.ctx, s) on g and stores its result in *dst.
//
// Because S and T are bound by the receiver type, callers can pass any scope
// value assignable to S (such as a concrete scope or a composed interface
// embedding S) without explicit generic type arguments.
//
// Callers must not read or write *dst concurrently until g.Wait returns. If
// g.Wait returns a non-nil error, the contents of *dst are unspecified.
func (src Source[S, T]) Fetch(g *Group, s S, dst *T) {
	g.wg.Go(func() {
		v, err := src(g.ctx, s)
		if err != nil {
			g.recordErr(err)
			return
		}
		*dst = v
	})
}

// Fetch schedules a(g.ctx) on g and stores its result in *dst.
//
// Callers must not read or write *dst concurrently until g.Wait returns. If
// g.Wait returns a non-nil error, the contents of *dst are unspecified.
func (a Ambient[T]) Fetch(g *Group, dst *T) {
	g.wg.Go(func() {
		v, err := a(g.ctx)
		if err != nil {
			g.recordErr(err)
			return
		}
		*dst = v
	})
}

// FetchFunc schedules an arbitrary context-taking producer function on g and
// stores its result in *dst. For Ambient[T] values, prefer a.Fetch(g, &dst).
//
// Callers must not read or write *dst concurrently until g.Wait returns. If
// g.Wait returns a non-nil error, the contents of *dst are unspecified.
func FetchFunc[T any, F ~func(context.Context) (T, error)](g *Group, fn F, dst *T) {
	g.wg.Go(func() {
		v, err := fn(g.ctx)
		if err != nil {
			g.recordErr(err)
			return
		}
		*dst = v
	})
}

// Fetch schedules every source in srcs concurrently on g within scope S and
// stores their results in input order into *dst.
//
// Because S and T are bound by the receiver type, callers can pass any scope
// value assignable to S without explicit generic type arguments.
//
// Callers must not read or write *dst concurrently until g.Wait returns. If
// g.Wait returns a non-nil error, the contents of *dst are unspecified.
func (srcs Sources[S, T]) Fetch(g *Group, s S, dst *[]T) {
	if len(srcs) == 0 {
		*dst = nil
		return
	}
	out := make([]T, len(srcs))
	*dst = out
	for i, src := range srcs {
		src.Fetch(g, s, &out[i])
	}
}

// FanOut evaluates every source in srcs concurrently within scope S, returning
// results in input order. The first non-nil error cancels sibling evaluations
// and is returned.
func (srcs Sources[S, T]) FanOut(ctx context.Context, s S) ([]T, error) {
	if len(srcs) == 0 {
		return nil, nil
	}
	var out []T
	g := NewGroup(ctx)
	srcs.Fetch(g, s, &out)
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}
