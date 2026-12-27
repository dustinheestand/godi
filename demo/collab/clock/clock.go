// Package clock provides a stateful Clock collaborator backed by a Source
// dependency and an unscoped source.Ambient[time.Time] powered by it.
//
// Like registry and ledger, production Clock carries zero test-only mutation
// methods; tests wire a real *Clock with a controllable Source via clocktest.
package clock

import (
	"context"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/source"
)

// Source supplies the current wall-clock time to Clock.
type Source interface {
	Now() time.Time
}

type systemSource struct{}

func (systemSource) Now() time.Time { return time.Now() }

// Clock is a stateful collaborator wrapping a time Source.
// Source is exported for clean struct construction and treated as immutable.
type Clock struct {
	Source Source
}

// NewSystem returns a Clock backed by time.Now.
func NewSystem() *Clock {
	return &Clock{Source: systemSource{}}
}

// Now returns the current time from the backing Source.
func (c *Clock) Now() time.Time {
	return c.Source.Now()
}

type nowModule struct {
	fx.In
	Clock *Clock
}

func (m nowModule) produce(_ context.Context) (time.Time, error) {
	return m.Clock.Now(), nil
}

// Module provides source.Ambient[time.Time] backed by *Clock.
func Module() fx.Option {
	return fx.Provide(func(m nowModule) source.Ambient[time.Time] {
		return m.produce
	})
}
