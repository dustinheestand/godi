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

// CommitPromoteHandler serves POST /webhooks/git-tag. It enters ONLY
// CommitPromoteScope once—all CommitPromoteScope, AuthorScope, and GateScope
// sources (including JSON decoding and lazy async author resolution) share
// CommitPromoteScope's singleflight cache automatically.
type CommitPromoteHandler struct {
	decision  source.Source[GateScope, domain.GateDecision]
	artifacts source.Source[GateScope, []domain.ArtifactID]
	ticket    source.Source[CommitPromoteScope, domain.TicketID]
	record    RecordPromotionFunc
}

type commitPromoteHandlerIn struct {
	fx.In
	Decision  source.Source[GateScope, domain.GateDecision]
	Artifacts source.Source[GateScope, []domain.ArtifactID]
	Ticket    source.Source[CommitPromoteScope, domain.TicketID]
	Record    RecordPromotionFunc
}

func provideCommitPromoteHandler() fx.Option {
	return fx.Provide(newCommitPromoteHandler)
}

func newCommitPromoteHandler(in commitPromoteHandlerIn) *CommitPromoteHandler {
	return &CommitPromoteHandler{
		decision:  in.Decision,
		artifacts: in.Artifacts,
		ticket:    in.Ticket,
		record:    in.Record,
	}
}

func (h *CommitPromoteHandler) Handle(ctx context.Context, req wire.InboundRequest) (PromoteResult, error) {
	s := CommitPromoteScope{Req: req}
	ctx = scope.Enter(ctx, s)

	decision, err := h.decision(ctx, s)
	if err != nil {
		return PromoteResult{}, fmt.Errorf("commit promote: %w", err)
	}
	if !decision.Allowed {
		return PromoteResult{Decision: decision}, nil
	}

	artifacts, err := h.artifacts(ctx, s)
	if err != nil {
		return PromoteResult{}, fmt.Errorf("commit promote: %w", err)
	}
	ticket, err := h.ticket(ctx, s)
	if err != nil {
		return PromoteResult{}, fmt.Errorf("commit promote: %w", err)
	}

	receipt, err := h.record(ctx, RecordPromotionRequest{
		Env:        decision.TargetEnv,
		Artifacts:  artifacts,
		PromotedBy: decision.Initiator,
		ApprovedBy: decision.RequestedBy,
		TicketID:   ticket,
	})
	if err != nil {
		return PromoteResult{}, fmt.Errorf("commit promote: %w", err)
	}
	return PromoteResult{
		Decision: decision,
		Receipt:  &receipt,
	}, nil
}
