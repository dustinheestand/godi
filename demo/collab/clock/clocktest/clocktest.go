// Package clocktest constructs a real *clock.Clock backed by a controllable
// Controller.
package clocktest

import (
	"sync"
	"testing"
	"time"

	"github.com/dustinheestand/godi/demo/collab/clock"
)

// Controller drives a deterministic *clock.Clock in tests.
type Controller struct {
	mu  sync.RWMutex
	now time.Time
}

// New returns a real *clock.Clock frozen at initial along with its Controller.
func New(t testing.TB, initial time.Time) (*clock.Clock, *Controller) {
	t.Helper()
	ctrl := &Controller{now: initial}
	return &clock.Clock{NowFunc: ctrl.Now}, ctrl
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
