package gatekeeper

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/collab/ledger"
	"github.com/dustinheestand/godi-demo/domain"
)

// RecordPromotionRequest encapsulates the inputs to the promotion write handler.
type RecordPromotionRequest struct {
	Env        domain.Environment
	Artifacts  []domain.ArtifactID
	PromotedBy domain.AuthorHandle
	ApprovedBy domain.Caller
	TicketID   domain.TicketID
}

// RecordPromotionFunc is the write handler stored in the graph.
type RecordPromotionFunc func(ctx context.Context, req RecordPromotionRequest) (domain.PromotionReceipt, error)

type promotionWriterModule struct {
	fx.In

	Ledger *ledger.Ledger
	Now    source.Ambient[time.Time]
}

func (m promotionWriterModule) record(ctx context.Context, req RecordPromotionRequest) (domain.PromotionReceipt, error) {
	now, err := m.Now(ctx)
	if err != nil {
		return domain.PromotionReceipt{}, fmt.Errorf("recording promotion: %w", err)
	}
	receipt, err := m.Ledger.RecordPromotion(ctx, ledger.RecordInput{
		Env:         req.Env,
		ArtifactIDs: req.Artifacts,
		PromotedBy:  req.PromotedBy,
		ApprovedBy:  req.ApprovedBy,
		TicketID:    req.TicketID,
		Now:         now,
	})
	if err != nil {
		return domain.PromotionReceipt{}, fmt.Errorf("recording promotion to %s: %w", req.Env, err)
	}
	return receipt, nil
}

func providePromotionWriter() fx.Option {
	return fx.Provide(func(m promotionWriterModule) RecordPromotionFunc {
		return m.record
	})
}
