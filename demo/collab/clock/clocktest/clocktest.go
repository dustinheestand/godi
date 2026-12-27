// Package clocktest constructs a real *clock.Clock backed by a private,
// controllable Source alongside a behavioral Controller.
package clocktest

import (
	"sync"
	"testing"
	"time"

	"github.com/dustinheestand/godi-demo/collab/clock"
)

// Controller drives a deterministic *clock.Clock in tests.
type Controller struct {
	src *testSource
}

// New returns a real *clock.Clock frozen at initial along with its Controller.
func New(t testing.TB, initial time.Time) (*clock.Clock, *Controller) {
	t.Helper()
	ts := &testSource{now: initial}
	return &clock.Clock{Source: ts}, &Controller{src: ts}
}

func (c *Controller) Set(t time.Time) {
	c.src.mu.Lock()
	c.src.now = t
	c.src.mu.Unlock()
}

func (c *Controller) Advance(d time.Duration) {
	c.src.mu.Lock()
	c.src.now = c.src.now.Add(d)
	c.src.mu.Unlock()
}

func (c *Controller) Now() time.Time {
	return c.src.Now()
}

type testSource struct {
	mu  sync.RWMutex
	now time.Time
}

func (s *testSource) Now() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.now
}
