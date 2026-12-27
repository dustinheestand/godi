package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

// CommitPromoteHandler serves the CommitPromote RPC. It enters ONLY
// CommitPromoteScope once—all CommitPromoteScope, AuthorScope, and GateScope
// sources automatically share CommitPromoteScope's singleflight cache.
type CommitPromoteHandler struct {
	decision source.Source[GateScope, domain.GateDecision]
	record   RecordPromotionFunc
}

type commitPromoteHandlerIn struct {
	fx.In
	Decision source.Source[GateScope, domain.GateDecision]
	Record   RecordPromotionFunc
}

func provideCommitPromoteHandler() fx.Option {
	return fx.Provide(newCommitPromoteHandler)
}

func newCommitPromoteHandler(in commitPromoteHandlerIn) *CommitPromoteHandler {
	return &CommitPromoteHandler{
		decision: in.Decision,
		record:   in.Record,
	}
}

func (h *CommitPromoteHandler) Handle(ctx context.Context, req domain.CommitPromoteRequest) (domain.PromoteResponse, error) {
	s := CommitPromoteScope{Req: req}
	ctx = scope.Enter(ctx, s)

	decision, err := h.decision(ctx, s)
	if err != nil {
		return domain.PromoteResponse{}, fmt.Errorf("commit promote: %w", err)
	}
	if !decision.Allowed {
		return domain.PromoteResponse{Decision: decision}, nil
	}

	receipt, err := h.record(ctx, RecordPromotionRequest{
		Env:        decision.TargetEnv,
		Artifacts:  req.Artifacts,
		PromotedBy: decision.Initiator,
		ApprovedBy: decision.RequestedBy,
		TicketID:   req.TicketID,
	})
	if err != nil {
		return domain.PromoteResponse{}, fmt.Errorf("commit promote: %w", err)
	}
	return domain.PromoteResponse{
		Decision: decision,
		Receipt:  &receipt,
	}, nil
}
