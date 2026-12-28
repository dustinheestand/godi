package clock_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi/source"
)

func TestClockModule_readsFromInjectedNowFunc(t *testing.T) {
	base := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	clkMod, ctrl := clocktest.Module(t, base)

	var nowSrc source.Ambient[time.Time]
	app := fxtest.New(t,
		fx.NopLogger,
		clkMod,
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
