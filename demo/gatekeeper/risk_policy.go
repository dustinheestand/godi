package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

const maxProdAuthorRiskScore domain.AuthorRiskScore = 50

func provideAuthorRiskPolicy() fx.Option {
	return ProvideArtifactPolicy(highRiskPolicyPluginModule.produce, scope.WithName("plugin.author-risk"))
}

type highRiskPolicyPluginModule struct {
	fx.In

	Risk source.Source[AuthorScope, domain.AuthorRiskScore]
	Env  source.Source[GateScope, domain.Environment]
}

func (m highRiskPolicyPluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	var (
		risk domain.AuthorRiskScore
		env  domain.Environment
	)
	g := source.NewGroup(ctx)
	m.Risk.Fetch(g, s.Parent, &risk)
	m.Env.Fetch(g, s.Parent, &env)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating author-risk policy: %w", err)
	}
	return evaluateAuthorRiskPolicy(risk, env), nil
}

func evaluateAuthorRiskPolicy(risk domain.AuthorRiskScore, env domain.Environment) domain.PolicyVerdict {
	if env != domain.EnvProd {
		return domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "author risk threshold enforced in prod only"}
	}
	if risk >= maxProdAuthorRiskScore {
		return domain.PolicyVerdict{
			Policy: "author-risk",
			Passed: false,
			Reason: fmt.Sprintf("author risk score %d meets or exceeds prod limit %d", risk, maxProdAuthorRiskScore),
		}
	}
	return domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "author risk score within prod limit"}
}
