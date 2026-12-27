package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

func provideAuthorTrust() fx.Option {
	return fx.Provide(scope.Scoped(authorTrustModule.produce, scope.WithName("authorTrust")))
}

type authorTrustModule struct {
	fx.In

	Risk source.Source[AuthorScope, domain.AuthorRiskScore]
}

func (m authorTrustModule) produce(ctx context.Context, s AuthorScope) (domain.TrustLevel, error) {
	risk, err := m.Risk(ctx, s)
	if err != nil {
		return domain.TrustUntrusted, fmt.Errorf("producing authorTrust: %w", err)
	}
	return deriveTrustLevel(risk), nil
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
