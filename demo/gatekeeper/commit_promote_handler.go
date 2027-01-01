package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type commitPromoteFunc func(ctx context.Context, req wire.InboundRequest) (wire.PromoteResponse, error)

// commitPromoteHandlerModule serves POST /webhooks/git-tag. Entering
// CommitPromoteScope once shares its singleflight cache across all
// CommitPromoteScope, AuthorScope, and GateScope sources automatically, and
// entering PromotedScope after commit derives the post-write PromotionAudit.
type commitPromoteHandlerModule struct {
	fx.In
	Decision  source.Source[GateScope, domain.GateDecision]
	Artifacts source.Source[GateScope, []domain.ArtifactID]
	Ticket    source.Source[CommitPromoteScope, domain.TicketID]
	Record    RecordPromotionFunc
	Audit     source.Source[PromotedScope, domain.PromotionAudit]
}

func provideCommitPromoteHandler() fx.Option {
	return fx.Options(
		fxscope.RegisterScope[CommitPromoteScope](),
		fx.Provide(func(m commitPromoteHandlerModule) commitPromoteFunc { return m.handle }),
	)
}

func (m commitPromoteHandlerModule) handle(ctx context.Context, req wire.InboundRequest) (wire.PromoteResponse, error) {
	s := CommitPromoteScope{Req: req}
	ctx = scope.Enter(ctx, s)

	decision, err := m.Decision(ctx, s)
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("commit promote: %w", err)
	}
	if !decision.Allowed {
		return wire.PromoteResponse{Decision: decision}, nil
	}

	artifacts, err := m.Artifacts(ctx, s)
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("commit promote: %w", err)
	}
	ticket, err := m.Ticket(ctx, s)
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("commit promote: %w", err)
	}

	receipt, err := m.Record(ctx, RecordPromotionRequest{
		Env:        decision.TargetEnv,
		Artifacts:  artifacts,
		PromotedBy: decision.Initiator,
		ApprovedBy: decision.RequestedBy,
		TicketID:   ticket,
	})
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("commit promote: %w", err)
	}

	post := PromotedScope{Pre: s, Receipt: receipt}
	postCtx := scope.Enter(ctx, post)
	audit, err := m.Audit(postCtx, post)
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("commit promote: %w", err)
	}
	return wire.PromoteResponse{
		Decision: decision,
		Receipt:  &receipt,
		Audit:    &audit,
	}, nil
}
