package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func providePromotionAudit() fx.Option {
	return fx.Options(
		fxscope.From(extractPromotionReceipt, scope.WithName("promotionReceipt")),
		fxscope.Provide(promotionAuditModule.produce, scope.WithName("promotionAudit")),
	)
}

func extractPromotionReceipt(s PromotedScope) (domain.PromotionReceipt, error) {
	return s.Receipt, nil
}

// promotionAuditModule derives a post-write PromotionAudit inside PromotedScope.
// It reuses pre-write singleflight caches via s.Pre (AuthorRiskScore, FreezeWindow)
// and the request-keyed ArtifactEntityScope pool (ArtifactRecord) with zero
// redundant outbound RPCs, while reading post-commit state from Ledger.
type promotionAuditModule struct {
	fx.In

	Receipt  source.Source[PromotedScope, domain.PromotionReceipt]
	Risk     source.Source[AuthorScope, domain.AuthorRiskScore]
	Freeze   source.Source[GateScope, domain.FreezeWindow]
	Artifact source.Source[ArtifactEntityScope, domain.ArtifactRecord]
	Ledger   *ledger.Ledger
}

func (m promotionAuditModule) produce(ctx context.Context, s PromotedScope) (domain.PromotionAudit, error) {
	receipt, err := m.Receipt(ctx, s)
	if err != nil {
		return domain.PromotionAudit{}, fmt.Errorf("producing promotionAudit: %w", err)
	}

	var (
		risk    domain.AuthorRiskScore
		freeze  domain.FreezeWindow
		records = make([]domain.ArtifactRecord, len(receipt.ArtifactIDs))
	)
	g := source.NewGroup(ctx)
	m.Risk.Fetch(g, s.Pre, &risk)
	m.Freeze.Fetch(g, s.Pre, &freeze)
	for i, id := range receipt.ArtifactIDs {
		m.Artifact.Fetch(g, ArtifactEntityScope{ID: id}, &records[i])
	}
	if err := g.Wait(); err != nil {
		return domain.PromotionAudit{}, fmt.Errorf("producing promotionAudit: %w", err)
	}

	envCount := 0
	for _, p := range m.Ledger.ListPromotions() {
		if p.Env == receipt.Env {
			envCount++
		}
	}
	return buildPromotionAudit(receipt, risk, freeze, envCount, records), nil
}

func buildPromotionAudit(
	receipt domain.PromotionReceipt,
	risk domain.AuthorRiskScore,
	freeze domain.FreezeWindow,
	envCount int,
	records []domain.ArtifactRecord,
) domain.PromotionAudit {
	emergencyOverride := receipt.Env == domain.EnvProd &&
		!freeze.Start.IsZero() &&
		!receipt.RecordedAt.Before(freeze.Start) &&
		receipt.RecordedAt.Before(freeze.End)

	artifacts := make([]domain.PromotedArtifactAudit, len(records))
	for i, r := range records {
		artifacts[i] = domain.PromotedArtifactAudit{
			ArtifactID: r.ID,
			Digest:     r.Digest,
			CommitSHA:  r.CommitSHA,
			BuiltBy:    r.BuiltBy,
		}
	}
	return domain.PromotionAudit{
		PromotionID:       receipt.PromotionID,
		LedgerVersion:     receipt.LedgerVersion,
		TicketID:          receipt.TicketID,
		TargetEnv:         receipt.Env,
		Initiator:         receipt.PromotedBy,
		InitiatorRisk:     risk,
		EmergencyOverride: emergencyOverride,
		EnvPromotionCount: envCount,
		Artifacts:         artifacts,
	}
}
