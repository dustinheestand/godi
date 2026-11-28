package conventional

import (
	"context"
	"sync"
)

// errGroup is a minimal cancel-on-first-error goroutine group (mirroring
// golang.org/x/sync/errgroup using only the Go standard library).
type errGroup struct {
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	errOnce sync.Once
	err     error
}

func newErrGroup(ctx context.Context) *errGroup {
	gctx, cancel := context.WithCancel(ctx)
	return &errGroup{ctx: gctx, cancel: cancel}
}

func (g *errGroup) Go(fn func(context.Context) error) {
	g.wg.Go(func() {
		if err := fn(g.ctx); err != nil {
			g.errOnce.Do(func() {
				g.err = err
				g.cancel()
			})
		}
	})
}

func (g *errGroup) Wait() error {
	g.wg.Wait()
	g.cancel()
	return g.err
}
