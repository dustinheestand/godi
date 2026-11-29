package source

import (
	"context"
	"sync"
)

// Group runs any number of independent sources concurrently—including across
// different scopes (such as parent and child scopes) and Ambient sources—and
// cancels sibling goroutines on the first non-nil error.
//
// A Group is single-use: callers must not schedule additional work on g after
// calling Wait.
//
// Typical usage inside a module's produce method:
//
//	g := source.NewGroup(ctx)
//	art   := source.Go(g, s, m.Artifact)
//	env   := source.Go(g, s.Parent, m.Env)
//	trust := source.Go(g, s.Parent, m.Trust)
//	now   := source.GoFunc(g, m.Now)
//	if err := g.Wait(); err != nil {
//	    return PolicyVerdict{}, err
//	}
//	// Read *art, *env, *trust, *now safely only after Wait returns nil.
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

// Go schedules src(g.ctx, s) on g and returns a pointer to its result.
//
// The returned pointer must not be dereferenced until g.Wait returns; reading
// it concurrently is a data race. If g.Wait returns a non-nil error, the value
// pointed to is unspecified.
func Go[S Scope, T any](g *Group, s S, src Source[S, T]) *T {
	var out T
	g.wg.Go(func() {
		v, err := src(g.ctx, s)
		if err != nil {
			g.recordErr(err)
			return
		}
		out = v
	})
	return &out
}

// GoFunc schedules any context-taking producer function—including an
// Ambient[T] or an ad-hoc closure—on g and returns a pointer to its result.
//
// The returned pointer must not be dereferenced until g.Wait returns; reading
// it concurrently is a data race. If g.Wait returns a non-nil error, the value
// pointed to is unspecified.
func GoFunc[T any, F ~func(context.Context) (T, error)](g *Group, fn F) *T {
	var out T
	g.wg.Go(func() {
		v, err := fn(g.ctx)
		if err != nil {
			g.recordErr(err)
			return
		}
		out = v
	})
	return &out
}

// FanOut evaluates a homogeneous slice of sources (such as a MultiBinder
// plugin group) concurrently within scope S, returning results in input order.
// The first non-nil error cancels sibling evaluations and is returned.
func FanOut[S Scope, T any](
	ctx context.Context,
	s S,
	sources []Source[S, T],
) ([]T, error) {
	if len(sources) == 0 {
		return nil, nil
	}
	g := NewGroup(ctx)
	ptrs := make([]*T, len(sources))
	for i, src := range sources {
		ptrs[i] = Go(g, s, src)
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	results := make([]T, len(sources))
	for i, p := range ptrs {
		results[i] = *p
	}
	return results, nil
}
