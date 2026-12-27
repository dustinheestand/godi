package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi-demo/domain"
)

type dryRunHandlerController struct {
	decisions []fakesource.Entry[GateScope, domain.GateDecision]
}

func setUpDryRunHandler(t *testing.T) (*DryRunHandler, *dryRunHandlerController) {
	t.Helper()
	ctrl := &dryRunHandlerController{}
	sut := buildWithFx[*DryRunHandler](t,
		provideDryRunHandler(),
		fx.Supply(fakesource.ProducingEntries(t, &ctrl.decisions)),
	)
	return sut, ctrl
}

func TestDryRunHandler_returnsDecision(t *testing.T) {
	req := domain.DryRunRequest{}
	sut, ctrl := setUpDryRunHandler(t)
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{
			Scope: DryRunScope{Req: req},
			Value: domain.GateDecision{
				Allowed:        true,
				TargetEnv:      domain.EnvProd,
				Initiator:      "alice",
				InitiatorTrust: domain.TrustMaintainer,
			},
		},
	}

	got, err := sut.Handle(t.Context(), req)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	want := domain.DryRunResponse{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("DryRunResponse mismatch (-want +got):\n%s", diff)
	}
}

func TestDryRunHandler_propagatesDecisionError(t *testing.T) {
	req := domain.DryRunRequest{}
	sut, ctrl := setUpDryRunHandler(t)
	boom := errors.New("decision failed")
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{Scope: DryRunScope{Req: req}, Err: boom},
	}

	if _, err := sut.Handle(t.Context(), req); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
