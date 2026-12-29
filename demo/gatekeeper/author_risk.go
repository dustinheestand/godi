package gatekeeper

import (
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
)

func provideAuthorRiskScore() fx.Option {
	return fxscope.MapPure[AuthorScope](computeAuthorRiskScore, scope.WithName("authorRiskScore"))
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
