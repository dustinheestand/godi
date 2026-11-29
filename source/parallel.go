package source

import (
	"context"
	"sync"
)

// Group runs any number of independent sources concurrently (including across
// different scopes, parent/child scopes, and Ambient sources) and cancels
// sibling goroutines on the first error.
//
// Typical usage inside a module's produce method:
//
//	g := source.NewGroup(ctx)
//	art   := source.Go(g, s, m.Artifact)
//	env   := source.Go(g, s.Parent, m.Env)
//	trust := source.Go(g, s.Parent, m.Trust)
//	now   := source.GoFunc(g, m.Now)
//	if err := g.Wait(); err != nil {
//	    return domain.PolicyVerdict{}, err
//	}
//	// Read *art, *env, *trust, *now safely after Wait succeeds.
type Group struct {
	ctx    context.Context
	cancel context.CancelFunc

	wg       sync.WaitGroup
	mu       sync.Mutex
	firstErr error
}

// NewGroup creates a Group derived from ctx.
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

// Wait blocks until all goroutines launched in g have finished and returns the
// first non-nil error, if any.
func (g *Group) Wait() error {
	g.wg.Wait()
	g.cancel()
	return g.firstErr
}

// Go schedules src(g.ctx, s) on g and returns a pointer populated before
// g.Wait() returns nil.
func Go[S Scope, T any](g *Group, s S, src Source[S, T]) *T {
	var out T
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		v, err := src(g.ctx, s)
		if err != nil {
			g.recordErr(err)
			return
		}
		out = v
	}()
	return &out
}

// GoFunc schedules any context-taking producer function—including an
// Ambient[T] or an ad-hoc closure—on g and returns a pointer populated before
// g.Wait() returns nil.
func GoFunc[T any, F ~func(context.Context) (T, error)](g *Group, fn F) *T {
	var out T
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		v, err := fn(g.ctx)
		if err != nil {
			g.recordErr(err)
			return
		}
		out = v
	}()
	return &out
}

// FanOut evaluates a homogeneous slice of sources (such as a MultiBinder
// plugin group) concurrently within scope S and returns results in input order.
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
