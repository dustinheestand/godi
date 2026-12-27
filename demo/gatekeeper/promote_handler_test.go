package gatekeeper

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi-demo/domain"
)

type promoteHandlerController struct {
	decisions   []fakesource.Entry[GateScope, domain.GateDecision]
	receipt     domain.PromotionReceipt
	recordErr   error
	recordCalls int
	lastRecord  RecordPromotionRequest
}

func setUpPromoteHandler(t *testing.T) (*PromoteHandler, *promoteHandlerController) {
	t.Helper()
	ctrl := &promoteHandlerController{}
	var record RecordPromotionFunc = func(_ context.Context, r RecordPromotionRequest) (domain.PromotionReceipt, error) {
		ctrl.recordCalls++
		ctrl.lastRecord = r
		if ctrl.recordErr != nil {
			return domain.PromotionReceipt{}, ctrl.recordErr
		}
		return ctrl.receipt, nil
	}
	sut := buildWithFx[*PromoteHandler](t,
		providePromoteHandler(),
		fx.Supply(
			fakesource.ProducingEntries(t, &ctrl.decisions),
			record,
		),
	)
	return sut, ctrl
}

func TestPromoteHandler_writesPromotionWhenAllowed(t *testing.T) {
	req := domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{TicketID: "REL-1"},
			Bundle:   domain.ArtifactBundle{Refs: []domain.ArtifactID{"api@v1"}},
		},
	}
	sut, ctrl := setUpPromoteHandler(t)
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{
			Scope: PromoteScope{Req: req},
			Value: domain.GateDecision{
				Allowed:     true,
				TargetEnv:   domain.EnvProd,
				Initiator:   "alice",
				RequestedBy: domain.Caller{Subject: "bot"},
			},
		},
	}
	ctrl.receipt = domain.PromotionReceipt{PromotionID: "promo-0001", TicketID: "REL-1"}

	got, err := sut.Handle(t.Context(), req)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	want := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:     true,
			TargetEnv:   domain.EnvProd,
			Initiator:   "alice",
			RequestedBy: domain.Caller{Subject: "bot"},
		},
		Receipt: &domain.PromotionReceipt{PromotionID: "promo-0001", TicketID: "REL-1"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if ctrl.recordCalls != 1 {
		t.Fatalf("expected 1 record call, got %d", ctrl.recordCalls)
	}
	wantRecord := RecordPromotionRequest{
		Env:        domain.EnvProd,
		Artifacts:  []domain.ArtifactID{"api@v1"},
		PromotedBy: "alice",
		ApprovedBy: domain.Caller{Subject: "bot"},
		TicketID:   "REL-1",
	}
	if diff := cmp.Diff(wantRecord, ctrl.lastRecord); diff != "" {
		t.Fatalf("RecordPromotionRequest mismatch (-want +got):\n%s", diff)
	}
}

func TestPromoteHandler_skipsWriteWhenBlocked(t *testing.T) {
	req := domain.PromoteRequest{}
	sut, ctrl := setUpPromoteHandler(t)
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{
			Scope: PromoteScope{Req: req},
			Value: domain.GateDecision{
				Allowed:         false,
				BlockingReasons: []string{"policy blocked"},
			},
		},
	}

	got, err := sut.Handle(t.Context(), req)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	want := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:         false,
			BlockingReasons: []string{"policy blocked"},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if ctrl.recordCalls != 0 {
		t.Fatalf("expected 0 record calls, got %d", ctrl.recordCalls)
	}
}

func TestPromoteHandler_propagatesErrors(t *testing.T) {
	req := domain.PromoteRequest{}
	boom := errors.New("boom")
	cases := []struct {
		name        string
		decisionErr error
		recordErr   error
		wantErr     error
	}{
		{name: "decision", decisionErr: boom, wantErr: boom},
		{name: "record", recordErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpPromoteHandler(t)
			ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
				{Scope: PromoteScope{Req: req}, Value: domain.GateDecision{Allowed: true}, Err: tc.decisionErr},
			}
			ctrl.recordErr = tc.recordErr

			if _, err := sut.Handle(t.Context(), req); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
