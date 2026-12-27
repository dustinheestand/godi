package gatekeeper

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/policyfile/policyfiletest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func TestFreezeWindowSource_omittedStoreReturnsZeroWindow(t *testing.T) {
	sut := buildWithFx[source.Source[GateScope, domain.FreezeWindow]](t, provideFreezeWindow())
	scopeToken := opaqueGateScope{}
	ctx := scope.Enter(t.Context(), scopeToken)

	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.FreezeWindow{}, got); diff != "" {
		t.Fatalf("FreezeWindow mismatch (-want +got):\n%s", diff)
	}
}

func TestFreezeWindowSource_readsFileOncePerScope(t *testing.T) {
	pf, pfCtrl := policyfiletest.New(t)
	sut := buildWithFx[source.Source[GateScope, domain.FreezeWindow]](t,
		provideFreezeWindow(),
		fx.Supply(pf),
	)
	want := domain.FreezeWindow{
		Start:  time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC),
		End:    time.Date(2026, 11, 28, 16, 0, 0, 0, time.UTC),
		Reason: "holiday freeze",
	}
	pfCtrl.SetFreezeWindow(want)

	scopeToken := opaqueGateScope{}
	ctx := scope.Enter(t.Context(), scopeToken)
	for range 3 {
		got, err := sut(ctx, scopeToken)
		if err != nil {
			t.Fatalf("sut: %v", err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("FreezeWindow mismatch (-want +got):\n%s", diff)
		}
	}
	if pfCtrl.ReadCount() != 1 {
		t.Fatalf("expected 1 memoized filesystem read per request, got %d", pfCtrl.ReadCount())
	}
}

func TestFreezeWindowSource_propagatesPolicyFileError(t *testing.T) {
	pf, pfCtrl := policyfiletest.New(t)
	sut := buildWithFx[source.Source[GateScope, domain.FreezeWindow]](t,
		provideFreezeWindow(),
		fx.Supply(pf),
	)
	boom := errors.New("disk read failed")
	pfCtrl.FailReads(boom)

	scopeToken := opaqueGateScope{}
	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
