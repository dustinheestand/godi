package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

// PromoteResult holds the pure domain decision and optional write receipt
// returned by PromoteHandler and CommitPromoteHandler.
type PromoteResult struct {
	Decision domain.GateDecision
	Receipt  *domain.PromotionReceipt
}

// PromoteHandler serves POST /v1/releases/{ticket_id}/promote, evaluating the
// shared GateScope graph and invoking the promotion write handler when allowed.
//
// Because inbound JSON decoding and path validation live in memoized boundary
// Sources, the handler never touches raw wire bytes directly—reading Artifacts
// and Ticket hits PromoteScope's existing cache.
type PromoteHandler struct {
	decision  source.Source[GateScope, domain.GateDecision]
	artifacts source.Source[GateScope, []domain.ArtifactID]
	ticket    source.Source[PromoteScope, domain.TicketID]
	record    RecordPromotionFunc
}

type promoteHandlerIn struct {
	fx.In
	Decision  source.Source[GateScope, domain.GateDecision]
	Artifacts source.Source[GateScope, []domain.ArtifactID]
	Ticket    source.Source[PromoteScope, domain.TicketID]
	Record    RecordPromotionFunc
}

func providePromoteHandler() fx.Option {
	return fx.Provide(newPromoteHandler)
}

func newPromoteHandler(in promoteHandlerIn) *PromoteHandler {
	return &PromoteHandler{
		decision:  in.Decision,
		artifacts: in.Artifacts,
		ticket:    in.Ticket,
		record:    in.Record,
	}
}

func (h *PromoteHandler) Handle(ctx context.Context, req wire.InboundRequest) (PromoteResult, error) {
	s := PromoteScope{Req: req}
	ctx = scope.Enter(ctx, s)

	decision, err := h.decision(ctx, s)
	if err != nil {
		return PromoteResult{}, fmt.Errorf("promote release: %w", err)
	}
	if !decision.Allowed {
		return PromoteResult{Decision: decision}, nil
	}

	artifacts, err := h.artifacts(ctx, s)
	if err != nil {
		return PromoteResult{}, fmt.Errorf("promote release: %w", err)
	}
	ticket, err := h.ticket(ctx, s)
	if err != nil {
		return PromoteResult{}, fmt.Errorf("promote release: %w", err)
	}

	receipt, err := h.record(ctx, RecordPromotionRequest{
		Env:        decision.TargetEnv,
		Artifacts:  artifacts,
		PromotedBy: decision.Initiator,
		ApprovedBy: decision.RequestedBy,
		TicketID:   ticket,
	})
	if err != nil {
		return PromoteResult{}, fmt.Errorf("promote release: %w", err)
	}
	return PromoteResult{
		Decision: decision,
		Receipt:  &receipt,
	}, nil
}
