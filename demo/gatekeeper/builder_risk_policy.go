package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideBuilderRiskPolicy() fx.Option {
	return ProvideArtifactPolicy(builderRiskPolicyPluginModule.produce, scope.WithName("plugin.artifact-builder-risk"))
}

// builderRiskPolicyPluginModule is a per-artifact policy (ArtifactScope) that
// blocks prod deployments when an artifact's BuiltBy author has risk >= 50.
// It lazily resolves AuthorEntityScope only in prod when BuiltBy is non-empty,
// coalescing with initiator and sibling-artifact lookups via EnterKeyed.
type builderRiskPolicyPluginModule struct {
	fx.In

	Artifact   source.Source[ArtifactEntityScope, domain.ArtifactRecord]
	Env        source.Source[EnvScope, domain.Environment]
	AuthorRisk source.Source[AuthorEntityScope, domain.AuthorRiskScore]
}

func (m builderRiskPolicyPluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	var (
		art domain.ArtifactRecord
		env domain.Environment
	)
	g := source.NewGroup(ctx)
	m.Artifact.Fetch(g, s.Entity, &art)
	m.Env.Fetch(g, s.Env, &env)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating artifact-builder-risk policy: %w", err)
	}
	if env != domain.EnvProd {
		return domain.PolicyVerdict{
			Policy: "artifact-builder-risk",
			Passed: true,
			Reason: "artifact builder risk threshold enforced in prod only",
		}, nil
	}
	if art.BuiltBy == "" {
		return domain.PolicyVerdict{
			Policy: "artifact-builder-risk",
			Passed: true,
			Reason: "no artifact builder recorded",
		}, nil
	}
	risk, err := m.AuthorRisk(ctx, AuthorEntityScope{Handle: art.BuiltBy})
	if err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating artifact-builder-risk policy: %w", err)
	}
	return evaluateBuilderRiskPolicy(art.BuiltBy, risk), nil
}

func evaluateBuilderRiskPolicy(builder domain.AuthorHandle, risk domain.AuthorRiskScore) domain.PolicyVerdict {
	if risk >= maxProdAuthorRiskScore {
		return domain.PolicyVerdict{
			Policy: "artifact-builder-risk",
			Passed: false,
			Reason: fmt.Sprintf("artifact builder %q risk score %d meets or exceeds prod limit %d", builder, risk, maxProdAuthorRiskScore),
		}
	}
	return domain.PolicyVerdict{
		Policy: "artifact-builder-risk",
		Passed: true,
		Reason: "artifact builder risk score within prod limit",
	}
}
