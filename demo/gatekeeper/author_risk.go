package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideAuthorRiskScore() fx.Option {
	return fx.Options(
		fxscope.MapPure[AuthorEntityScope](computeAuthorRiskScore, scope.WithName("authorRiskScore")),
		fxscope.Provide(initiatorRiskScoreModule.produce, scope.WithName("initiatorRiskScore")),
	)
}

func computeAuthorRiskScore(p domain.AuthorProfile) domain.AuthorRiskScore {
	score := p.RecentIncidents * 45
	if !p.SecurityTrained {
		score += 30
	}
	switch {
	case p.TenureDays < 90:
		score += 20
	case p.TenureDays < 365:
		score += 10
	}
	return domain.AuthorRiskScore(min(score, 100))
}

// initiatorRiskScoreModule bridges request-level AuthorScope into the
// request-keyed AuthorEntityScope pool so initiator and artifact-builder
// lookups for the same handle coalesce onto one Directory RPC.
type initiatorRiskScoreModule struct {
	fx.In

	Author     source.Source[AuthorScope, domain.AuthorHandle]
	EntityRisk source.Source[AuthorEntityScope, domain.AuthorRiskScore]
}

func (m initiatorRiskScoreModule) produce(ctx context.Context, s AuthorScope) (domain.AuthorRiskScore, error) {
	handle, err := m.Author(ctx, s)
	if err != nil {
		return 0, fmt.Errorf("producing initiatorRiskScore: %w", err)
	}
	return m.EntityRisk(ctx, AuthorEntityScope{Handle: handle})
}
