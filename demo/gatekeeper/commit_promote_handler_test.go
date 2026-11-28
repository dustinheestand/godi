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

type commitPromoteHandlerController struct {
	decisions   []fakesource.Entry[GateScope, domain.GateDecision]
	artifacts   []fakesource.Entry[GateScope, []domain.ArtifactID]
	tickets     []fakesource.Entry[CommitPromoteScope, domain.TicketID]
	audits      []fakesource.Entry[PromotedScope, domain.PromotionAudit]
	receipt     domain.PromotionReceipt
	recordErr   error
	recordCalls int
	lastRecord  RecordPromotionRequest
}

func setUpCommitPromoteHandler(t *testing.T) (commitPromoteFunc, *commitPromoteHandlerController) {
	t.Helper()
	ctrl := &commitPromoteHandlerController{}
	var record RecordPromotionFunc = func(_ context.Context, r RecordPromotionRequest) (domain.PromotionReceipt, error) {
		ctrl.recordCalls++
		ctrl.lastRecord = r
		if ctrl.recordErr != nil {
			return domain.PromotionReceipt{}, ctrl.recordErr
		}
		return ctrl.receipt, nil
	}
	sut := buildWithFx[commitPromoteFunc](t,
		provideCommitPromoteHandler(),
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

func TestCommitPromoteHandler_writesPromotionWhenAllowed(t *testing.T) {
	req := wire.InboundRequest{Body: []byte(`{"opaque":true}`)}
	scopeVal := CommitPromoteScope{Req: req}
	sut, ctrl := setUpCommitPromoteHandler(t)
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{
			Scope: scopeVal,
			Value: domain.GateDecision{
				Allowed:     true,
				TargetEnv:   domain.EnvProd,
				Initiator:   "alice",
				RequestedBy: domain.Caller{Subject: "git-webhook"},
			},
		},
	}
	ctrl.artifacts = []fakesource.Entry[GateScope, []domain.ArtifactID]{
		{Scope: scopeVal, Value: []domain.ArtifactID{"api@v1"}},
	}
	ctrl.tickets = []fakesource.Entry[CommitPromoteScope, domain.TicketID]{
		{Scope: scopeVal, Value: "CI-1"},
	}
	ctrl.receipt = domain.PromotionReceipt{PromotionID: "promo-0001", TicketID: "CI-1"}
	ctrl.audits = []fakesource.Entry[PromotedScope, domain.PromotionAudit]{
		{
			Scope: PromotedScope{Pre: scopeVal, Receipt: ctrl.receipt},
			Value: domain.PromotionAudit{PromotionID: "promo-0001", TicketID: "CI-1", EnvPromotionCount: 1},
		},
	}

	got, err := sut(t.Context(), req)
	if err != nil {
		t.Fatalf("commitPromote: %v", err)
	}
	want := wire.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:     true,
			TargetEnv:   domain.EnvProd,
			Initiator:   "alice",
			RequestedBy: domain.Caller{Subject: "git-webhook"},
		},
		Receipt: &domain.PromotionReceipt{PromotionID: "promo-0001", TicketID: "CI-1"},
		Audit:   &domain.PromotionAudit{PromotionID: "promo-0001", TicketID: "CI-1", EnvPromotionCount: 1},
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
		ApprovedBy: domain.Caller{Subject: "git-webhook"},
		TicketID:   "CI-1",
	}
	if diff := cmp.Diff(wantRecord, ctrl.lastRecord); diff != "" {
		t.Fatalf("RecordPromotionRequest mismatch (-want +got):\n%s", diff)
	}
}

func TestCommitPromoteHandler_skipsWriteWhenBlocked(t *testing.T) {
	req := wire.InboundRequest{}
	sut, ctrl := setUpCommitPromoteHandler(t)
	ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
		{
			Scope: CommitPromoteScope{Req: req},
			Value: domain.GateDecision{
				Allowed:         false,
				BlockingReasons: []string{"policy blocked"},
			},
		},
	}

	got, err := sut(t.Context(), req)
	if err != nil {
		t.Fatalf("commitPromote: %v", err)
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

func TestCommitPromoteHandler_propagatesErrors(t *testing.T) {
	req := wire.InboundRequest{}
	scopeVal := CommitPromoteScope{Req: req}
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
			sut, ctrl := setUpCommitPromoteHandler(t)
			ctrl.decisions = []fakesource.Entry[GateScope, domain.GateDecision]{
				{Scope: scopeVal, Value: domain.GateDecision{Allowed: true}, Err: tc.decisionErr},
			}
			ctrl.artifacts = []fakesource.Entry[GateScope, []domain.ArtifactID]{
				{Scope: scopeVal, Value: []domain.ArtifactID{"api@v1"}, Err: tc.artifactsErr},
			}
			ctrl.tickets = []fakesource.Entry[CommitPromoteScope, domain.TicketID]{
				{Scope: scopeVal, Value: "CI-1", Err: tc.ticketErr},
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
