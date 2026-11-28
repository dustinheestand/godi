package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fakesource"
)

type batchCheckHandlerController struct {
	results []fakesource.Entry[BatchCheckScope, domain.BatchCheckResult]
}

func setUpBatchCheckHandler(t *testing.T) (batchCheckFunc, *batchCheckHandlerController) {
	t.Helper()
	ctrl := &batchCheckHandlerController{}
	sut := buildWithFx[batchCheckFunc](t,
		provideBatchCheckHandler(),
		fx.Supply(fakesource.ProducingEntries(t, &ctrl.results)),
	)
	return sut, ctrl
}

func TestBatchCheckHandler_returnsResult(t *testing.T) {
	req := wire.InboundRequest{Body: []byte(`{"opaque":true}`)}
	sut, ctrl := setUpBatchCheckHandler(t)
	result := domain.BatchCheckResult{
		Allowed:        true,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		Deployments: []domain.DeploymentCheck{
			{TargetEnv: domain.EnvStaging, Allowed: true},
		},
	}
	ctrl.results = []fakesource.Entry[BatchCheckScope, domain.BatchCheckResult]{
		{Scope: BatchCheckScope{Req: req}, Value: result},
	}

	got, err := sut(t.Context(), req)
	if err != nil {
		t.Fatalf("batchCheck: %v", err)
	}
	if diff := cmp.Diff(wire.BatchCheckResponse{Result: result}, got); diff != "" {
		t.Fatalf("BatchCheckResponse mismatch (-want +got):\n%s", diff)
	}
}

func TestBatchCheckHandler_propagatesResultError(t *testing.T) {
	req := wire.InboundRequest{}
	sut, ctrl := setUpBatchCheckHandler(t)
	boom := errors.New("batch failed")
	ctrl.results = []fakesource.Entry[BatchCheckScope, domain.BatchCheckResult]{
		{Scope: BatchCheckScope{Req: req}, Err: boom},
	}

	if _, err := sut(t.Context(), req); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
