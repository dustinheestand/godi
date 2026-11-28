package gatekeeper

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fakesource"
)

type promoteHandlerController struct {
	decisions   []fakesource.Entry[GateScope, domain.GateDecision]
	artifacts   []fakesource.Entry[GateScope, []domain.ArtifactID]
	tickets     []fakesource.Entry[PromoteScope, domain.TicketID]
	audits      []fakesource.Entry[PromotedScope, domain.PromotionAudit]
	receipt     domain.PromotionReceipt
	recordErr   error
	recordCalls int
	lastRecord  RecordPromotionRequest
}

func setUpPromoteHandler(t *testing.T) (promoteFunc, *promoteHandlerController) {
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
	sut := buildWithFx[promoteFunc](t,
		providePromoteHandler(),
		fx.Supply(
			fakesource.ProducingEntries(t, &ctrl.decisions),
			fakesource.ProducingEntries(t, &ctrl.artifacts),
			fakesource.ProducingEntries(t, &ctrl.tickets),
			fakesource.ProducingEntries(t, &ctrl.audits),
			record,
		),
	)
	return sut, ctrl
}

func TestPromoteHandler_writesPromotionWhenAllowed(t *testing.T) {
	req := wire.InboundRequest{Body: []byte(`{"opaque":true}`)}
	scopeVal := PromoteScope{Req: req}
	sut, ctrl := setUpPromoteHandler(t)
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{
			Scope: scopeVal,
			Value: domain.GateDecision{
				Allowed:     true,
				TargetEnv:   domain.EnvProd,
				Initiator:   "alice",
				RequestedBy: domain.Caller{Subject: "bot"},
			},
		},
	}
	ctrl.artifacts = []fakesource.Entry[GateScope, []domain.ArtifactID]{
		{Scope: scopeVal, Value: []domain.ArtifactID{"api@v1"}},
	}
	ctrl.tickets = []fakesource.Entry[PromoteScope, domain.TicketID]{
		{Scope: scopeVal, Value: "REL-1"},
	}
	ctrl.receipt = domain.PromotionReceipt{PromotionID: "promo-0001", TicketID: "REL-1"}
	ctrl.audits = []fakesource.Entry[PromotedScope, domain.PromotionAudit]{
		{
			Scope: PromotedScope{Pre: scopeVal, Receipt: ctrl.receipt},
			Value: domain.PromotionAudit{PromotionID: "promo-0001", TicketID: "REL-1", EnvPromotionCount: 1},
		},
	}

	got, err := sut(t.Context(), req)
	if err != nil {
		t.Fatalf("promote: %v", err)
	}
	want := wire.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:     true,
			TargetEnv:   domain.EnvProd,
			Initiator:   "alice",
			RequestedBy: domain.Caller{Subject: "bot"},
		},
		Receipt: &domain.PromotionReceipt{PromotionID: "promo-0001", TicketID: "REL-1"},
		Audit:   &domain.PromotionAudit{PromotionID: "promo-0001", TicketID: "REL-1", EnvPromotionCount: 1},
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
	req := wire.InboundRequest{}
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

	got, err := sut(t.Context(), req)
	if err != nil {
		t.Fatalf("promote: %v", err)
	}
	want := wire.PromoteResponse{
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
	req := wire.InboundRequest{}
	scopeVal := PromoteScope{Req: req}
	boom := errors.New("boom")
	cases := []struct {
		name         string
		decisionErr  error
		artifactsErr error
		ticketErr    error
		recordErr    error
		auditErr     error
		wantErr      error
	}{
		{name: "decision", decisionErr: boom, wantErr: boom},
		{name: "artifacts", artifactsErr: boom, wantErr: boom},
		{name: "ticket", ticketErr: boom, wantErr: boom},
		{name: "record", recordErr: boom, wantErr: boom},
		{name: "audit", auditErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpPromoteHandler(t)
			ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
				{Scope: scopeVal, Value: domain.GateDecision{Allowed: true}, Err: tc.decisionErr},
			}
			ctrl.artifacts = []fakesource.Entry[GateScope, []domain.ArtifactID]{
				{Scope: scopeVal, Value: []domain.ArtifactID{"api@v1"}, Err: tc.artifactsErr},
			}
			ctrl.tickets = []fakesource.Entry[PromoteScope, domain.TicketID]{
				{Scope: scopeVal, Value: "REL-1", Err: tc.ticketErr},
			}
			ctrl.recordErr = tc.recordErr
			ctrl.receipt = domain.PromotionReceipt{PromotionID: "promo-0001"}
			ctrl.audits = []fakesource.Entry[PromotedScope, domain.PromotionAudit]{
				{Scope: PromotedScope{Pre: scopeVal, Receipt: ctrl.receipt}, Err: tc.auditErr},
			}

			if _, err := sut(t.Context(), req); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
