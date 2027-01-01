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

type promoteFunc func(ctx context.Context, req wire.InboundRequest) (wire.PromoteResponse, error)

// promoteHandlerModule serves POST /v1/releases/{ticket_id}/promote, evaluating
// the shared GateScope graph, invoking the promotion write handler when
// allowed, and then entering the post-write PromotedScope to derive the
// committed PromotionAudit.
type promoteHandlerModule struct {
	fx.In
	Decision  source.Source[GateScope, domain.GateDecision]
	Artifacts source.Source[GateScope, []domain.ArtifactID]
	Ticket    source.Source[PromoteScope, domain.TicketID]
	Record    RecordPromotionFunc
	Audit     source.Source[PromotedScope, domain.PromotionAudit]
}

func providePromoteHandler() fx.Option {
	return fx.Options(
		fxscope.RegisterScope[PromoteScope](),
		fx.Provide(func(m promoteHandlerModule) promoteFunc { return m.handle }),
	)
}

func (m promoteHandlerModule) handle(ctx context.Context, req wire.InboundRequest) (wire.PromoteResponse, error) {
	s := PromoteScope{Req: req}
	ctx = scope.Enter(ctx, s)

	decision, err := m.Decision(ctx, s)
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("promote release: %w", err)
	}
	if !decision.Allowed {
		return wire.PromoteResponse{Decision: decision}, nil
	}

	artifacts, err := m.Artifacts(ctx, s)
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("promote release: %w", err)
	}
	ticket, err := m.Ticket(ctx, s)
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("promote release: %w", err)
	}

	receipt, err := m.Record(ctx, RecordPromotionRequest{
		Env:        decision.TargetEnv,
		Artifacts:  artifacts,
		PromotedBy: decision.Initiator,
		ApprovedBy: decision.RequestedBy,
		TicketID:   ticket,
	})
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("promote release: %w", err)
	}

	post := PromotedScope{Pre: s, Receipt: receipt}
	postCtx := scope.Enter(ctx, post)
	audit, err := m.Audit(postCtx, post)
	if err != nil {
		return wire.PromoteResponse{}, fmt.Errorf("promote release: %w", err)
	}
	return wire.PromoteResponse{
		Decision: decision,
		Receipt:  &receipt,
		Audit:    &audit,
	}, nil
}
