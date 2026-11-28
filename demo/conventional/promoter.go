package conventional

import (
	"context"

	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
)

// PromotionCommitInput specifies a vetted promotion ready to be persisted and
// audited.
type PromotionCommitInput struct {
	Decision  domain.GateDecision
	TicketID  domain.TicketID
	Risk      domain.AuthorRiskScore
	Freeze    domain.FreezeWindow
	Artifacts []domain.ArtifactRecord
}

// PromotionAuditInput holds the committed receipt, post-commit ledger history,
// and cached pre-write evaluation context used to construct a PromotionAudit.
type PromotionAuditInput struct {
	Receipt       domain.PromotionReceipt
	InitiatorRisk domain.AuthorRiskScore
	Freeze        domain.FreezeWindow
	Artifacts     []domain.ArtifactRecord
	Promotions    []domain.PromotionReceipt
}

// BuildPromotionAudit derives a PromotionAudit purely from the committed
// receipt, post-commit ledger snapshot, and cached pre-write data.
func BuildPromotionAudit(in PromotionAuditInput) domain.PromotionAudit {
	envCount := 0
	for _, p := range in.Promotions {
		if p.Env == in.Receipt.Env {
			envCount++
		}
	}
	emergencyOverride := isProdFreezeActive(in.Receipt.Env, in.Freeze, in.Receipt.RecordedAt)

	artifacts := make([]domain.PromotedArtifactAudit, len(in.Artifacts))
	for i, r := range in.Artifacts {
		artifacts[i] = domain.PromotedArtifactAudit{
			ArtifactID: r.ID,
			Digest:     r.Digest,
			CommitSHA:  r.CommitSHA,
			BuiltBy:    r.BuiltBy,
		}
	}
	return domain.PromotionAudit{
		PromotionID:       in.Receipt.PromotionID,
		LedgerVersion:     in.Receipt.LedgerVersion,
		TicketID:          in.Receipt.TicketID,
		TargetEnv:         in.Receipt.Env,
		Initiator:         in.Receipt.PromotedBy,
		InitiatorRisk:     in.InitiatorRisk,
		EmergencyOverride: emergencyOverride,
		EnvPromotionCount: envCount,
		Artifacts:         artifacts,
	}
}

// Promoter commits allowed promotions to the promotion ledger and constructs
// post-write audit summaries without re-querying upstream services.
type Promoter struct {
	ledger PromotionLedger
	now    clock.NowFunc
}

// NewPromoter constructs a Promoter.
func NewPromoter(l PromotionLedger, now clock.NowFunc) *Promoter {
	return &Promoter{
		ledger: l,
		now:    now,
	}
}

// Commit writes the promotion to the ledger and builds its post-write audit.
func (p *Promoter) Commit(ctx context.Context, in PromotionCommitInput) (domain.PromotionReceipt, domain.PromotionAudit, error) {
	artifactIDs := make([]domain.ArtifactID, len(in.Artifacts))
	for i, a := range in.Artifacts {
		artifactIDs[i] = a.ID
	}
	receipt, err := p.ledger.RecordPromotion(ctx, ledger.RecordInput{
		Env:         in.Decision.TargetEnv,
		ArtifactIDs: artifactIDs,
		PromotedBy:  in.Decision.Initiator,
		ApprovedBy:  in.Decision.RequestedBy,
		TicketID:    in.TicketID,
		Now:         p.now(),
	})
	if err != nil {
		return domain.PromotionReceipt{}, domain.PromotionAudit{}, err
	}
	audit := BuildPromotionAudit(PromotionAuditInput{
		Receipt:       receipt,
		InitiatorRisk: in.Risk,
		Freeze:        in.Freeze,
		Artifacts:     in.Artifacts,
		Promotions:    p.ledger.ListPromotions(),
	})
	return receipt, audit, nil
}
