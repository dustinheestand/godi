// Package clock provides a wall-clock NowFunc collaborator and an unscoped
// source.Ambient[time.Time] powered by it via fx.
//
// Production code carries zero secret defaults: Module asks DI for NowFunc
// (production supplies clock.NowFunc(time.Now); tests use clocktest.Module).
package clock

import (
	"context"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/source"
)

// NowFunc returns the current wall-clock time.
type NowFunc func() time.Time

// Module provides source.Ambient[time.Time] backed by an injected NowFunc.
func Module() fx.Option {
	return fx.Provide(func(now NowFunc) source.Ambient[time.Time] {
		return func(context.Context) (time.Time, error) {
			return now(), nil
		}
	})
}
