package gatekeeper

import (
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
)

func provideAuthorTrust() fx.Option {
	return fxscope.MapPure[AuthorScope](deriveTrustFromProfile, scope.WithName("authorTrust"))
}

func deriveTrustFromProfile(p domain.AuthorProfile) domain.TrustLevel {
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
	switch {
	case score >= 80:
		return domain.TrustUntrusted
	case score == 0:
		return domain.TrustMaintainer
	case score <= 15:
		return domain.TrustTrusted
	default:
		return domain.TrustStandard
	}
}
