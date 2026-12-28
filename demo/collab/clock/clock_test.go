package clock_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
)

func TestClock_systemClockReturnsCurrentTime(t *testing.T) {
	before := time.Now()
	got := (&clock.Clock{}).Now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Fatalf("(&clock.Clock{}).Now() = %v, want between %v and %v", got, before, after)
	}
}

func TestClockModule_readsFromInjectedClock(t *testing.T) {
	base := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	clk, ctrl := clocktest.New(t, base)

	var nowSrc source.Ambient[time.Time]
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(clk),
		clock.Module(),
		fx.Populate(&nowSrc),
	)
	app.RequireStart()
	defer app.RequireStop()

	got, err := nowSrc(t.Context())
	if err != nil {
		t.Fatalf("nowSrc: %v", err)
	}
	if diff := cmp.Diff(base, got); diff != "" {
		t.Fatalf("initial Now mismatch (-want +got):\n%s", diff)
	}

	ctrl.Advance(90 * time.Minute)
	got, err = nowSrc(t.Context())
	if err != nil {
		t.Fatalf("nowSrc after Advance: %v", err)
	}
	if diff := cmp.Diff(base.Add(90*time.Minute), got); diff != "" {
		t.Fatalf("advanced Now mismatch (-want +got):\n%s", diff)
	}

	next := base.Add(24 * time.Hour)
	ctrl.Set(next)
	got, err = nowSrc(t.Context())
	if err != nil {
		t.Fatalf("nowSrc after Set: %v", err)
	}
	if diff := cmp.Diff(next, got); diff != "" {
		t.Fatalf("set Now mismatch (-want +got):\n%s", diff)
	}
}
