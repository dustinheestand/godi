package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

func provideAuthorRiskScore() fx.Option {
	return fx.Provide(scope.Scoped(authorRiskScoreModule.produce, scope.WithName("authorRiskScore")))
}

type authorRiskScoreModule struct {
	fx.In

	Profile source.Source[AuthorScope, domain.AuthorProfile]
}

func (m authorRiskScoreModule) produce(ctx context.Context, s AuthorScope) (domain.AuthorRiskScore, error) {
	p, err := m.Profile(ctx, s)
	if err != nil {
		return 0, fmt.Errorf("producing authorRiskScore: %w", err)
	}
	return computeAuthorRiskScore(p), nil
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
	if score > 100 {
		score = 100
	}
	return domain.AuthorRiskScore(score)
}
