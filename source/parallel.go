package source

import (
	"context"
	"sync"
)

// Group runs any number of independent sources concurrently—including across
// different scopes (such as parent and child scopes), homogeneous plugin
// slices (via FetchAll), and Ambient sources (via FetchFunc)—and cancels
// sibling goroutines on the first non-nil error.
//
// A Group is single-use: callers must not schedule additional work on g after
// calling Wait.
//
// Typical usage inside a module's produce method:
//
//	var (
//	    art   ArtifactRecord
//	    env   Environment
//	    trust TrustLevel
//	    now   time.Time
//	)
//	g := source.NewGroup(ctx)
//	source.Fetch(g, s, m.Artifact, &art)
//	source.Fetch(g, s.Parent, m.Env, &env)
//	source.Fetch[AuthorScope](g, s.Parent, m.Trust, &trust)
//	source.FetchFunc(g, m.Now, &now)
//	if err := g.Wait(); err != nil {
//	    return PolicyVerdict{}, err
//	}
//	// Read art, env, trust, now directly—zero pointer dereferences.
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
// Callers must not read or write *dst concurrently until g.Wait returns. If
// g.Wait returns a non-nil error, the contents of *dst are unspecified.
func Fetch[S Scope, T any](g *Group, s S, src Source[S, T], dst *T) {
	g.wg.Go(func() {
		v, err := src(g.ctx, s)
		if err != nil {
			g.recordErr(err)
			return
		}
		*dst = v
	})
}

// FetchFunc schedules any context-taking producer function—including an
// Ambient[T] or an ad-hoc closure—on g and stores its result in *dst.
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

// FetchAll schedules every source in sources concurrently on g within scope S
// and stores their results in input order into *dst.
//
// Callers must not read or write *dst concurrently until g.Wait returns. If
// g.Wait returns a non-nil error, the contents of *dst are unspecified.
func FetchAll[S Scope, T any](g *Group, s S, sources []Source[S, T], dst *[]T) {
	if len(sources) == 0 {
		*dst = nil
		return
	}
	out := make([]T, len(sources))
	*dst = out
	for i, src := range sources {
		Fetch(g, s, src, &out[i])
	}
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
	var out []T
	g := NewGroup(ctx)
	FetchAll(g, s, sources, &out)
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}
