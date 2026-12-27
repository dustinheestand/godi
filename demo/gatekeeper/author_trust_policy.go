package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideAuthorTrustPolicy() fx.Option {
	return ProvideGatePolicy(authorTrustPolicyPluginModule.produce, scope.WithName("plugin.author-trust"))
}

// authorTrustPolicyPluginModule is a request-level gate policy blocking
// untrusted authors from promoting to production.
type authorTrustPolicyPluginModule struct {
	fx.In

	Author source.Source[AuthorScope, domain.AuthorHandle]
	Trust  source.Source[AuthorScope, domain.TrustLevel]
	Env    source.Source[GateScope, domain.Environment]
}

func (m authorTrustPolicyPluginModule) produce(ctx context.Context, s GateScope) (domain.PolicyVerdict, error) {
	var (
		author domain.AuthorHandle
		trust  domain.TrustLevel
		env    domain.Environment
	)
	g := source.NewGroup(ctx)
	m.Author.Fetch(g, s, &author)
	m.Trust.Fetch(g, s, &trust)
	m.Env.Fetch(g, s, &env)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating author-trust policy: %w", err)
	}
	if trust == domain.TrustUntrusted && env == domain.EnvProd {
		return domain.PolicyVerdict{
			Policy: "author-trust",
			Passed: false,
			Reason: fmt.Sprintf("author %q has untrusted standing for prod", author),
		}, nil
	}
	return domain.PolicyVerdict{
		Policy: "author-trust",
		Passed: true,
		Reason: "author trust standing sufficient",
	}, nil
}
