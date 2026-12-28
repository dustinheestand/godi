// Package clocktest wires clock.Module() (or a bare clock.NowFunc) backed by a
// controllable Controller.
package clocktest

import (
	"sync"
	"testing"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/clock"
)

// Controller drives a deterministic wall clock in tests.
type Controller struct {
	mu  sync.RWMutex
	now time.Time
}

// New returns a controllable clock.NowFunc frozen at initial along with its Controller.
func New(t testing.TB, initial time.Time) (clock.NowFunc, *Controller) {
	t.Helper()
	ctrl := &Controller{now: initial}
	return ctrl.Now, ctrl
}

// Module wires clock.Module() backed by a controllable clock.NowFunc frozen at initial.
func Module(t testing.TB, initial time.Time) (fx.Option, *Controller) {
	t.Helper()
	nowFn, ctrl := New(t, initial)
	return fx.Options(clock.Module(), fx.Supply(nowFn)), ctrl
}

func (c *Controller) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func (c *Controller) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *Controller) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}
