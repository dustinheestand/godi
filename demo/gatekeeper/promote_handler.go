package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

// PromoteHandler serves PromoteRelease, evaluating the shared GateScope graph
// and invoking the promotion write handler when allowed.
type PromoteHandler struct {
	decision source.Source[GateScope, domain.GateDecision]
	record   RecordPromotionFunc
}

type promoteHandlerIn struct {
	fx.In
	Decision source.Source[GateScope, domain.GateDecision]
	Record   RecordPromotionFunc
}

func providePromoteHandler() fx.Option {
	return fx.Provide(newPromoteHandler)
}

func newPromoteHandler(in promoteHandlerIn) *PromoteHandler {
	return &PromoteHandler{
		decision: in.Decision,
		record:   in.Record,
	}
}

func (h *PromoteHandler) Handle(ctx context.Context, req domain.PromoteRequest) (domain.PromoteResponse, error) {
	s := PromoteScope{Req: req}
	ctx = scope.Enter(ctx, s)

	decision, err := h.decision(ctx, s)
	if err != nil {
		return domain.PromoteResponse{}, fmt.Errorf("promote release: %w", err)
	}
	if !decision.Allowed {
		return domain.PromoteResponse{Decision: decision}, nil
	}

	receipt, err := h.record(ctx, RecordPromotionRequest{
		Env:        decision.TargetEnv,
		Artifacts:  req.Release.Bundle.Refs,
		PromotedBy: decision.Initiator,
		ApprovedBy: decision.RequestedBy,
		TicketID:   req.Release.Metadata.TicketID,
	})
	if err != nil {
		return domain.PromoteResponse{}, fmt.Errorf("promote release: %w", err)
	}
	return domain.PromoteResponse{
		Decision: decision,
		Receipt:  &receipt,
	}, nil
}
