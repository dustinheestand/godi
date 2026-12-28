// Package clock provides a Clock collaborator and an unscoped
// source.Ambient[time.Time] powered by it.
//
// Production Clock carries zero test-only mutation methods; a zero Clock uses
// time.Now, while tests wire a controllable clock via clocktest.
package clock

import (
	"context"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/source"
)

// Clock supplies wall-clock time. When NowFunc is nil, Now calls time.Now.
type Clock struct {
	NowFunc func() time.Time
}

// Now returns the current time.
func (c *Clock) Now() time.Time {
	if c.NowFunc != nil {
		return c.NowFunc()
	}
	return time.Now()
}

// Module provides source.Ambient[time.Time] backed by *Clock.
func Module() fx.Option {
	return fx.Provide(func(c *Clock) source.Ambient[time.Time] {
		return func(context.Context) (time.Time, error) {
			return c.Now(), nil
		}
	})
}
