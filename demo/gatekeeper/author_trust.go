package gatekeeper

import (
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
)

func provideAuthorTrust() fx.Option {
	return fxscope.MapPure[AuthorScope](deriveTrustLevel, scope.WithName("authorTrust"))
}

func deriveTrustLevel(risk domain.AuthorRiskScore) domain.TrustLevel {
	switch {
	case risk >= 80:
		return domain.TrustUntrusted
	case risk == 0:
		return domain.TrustMaintainer
	case risk <= 15:
		return domain.TrustTrusted
	default:
		return domain.TrustStandard
	}
}
