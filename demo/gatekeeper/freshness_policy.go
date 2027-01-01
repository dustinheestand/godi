package gatekeeper

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi/demo/domain"
)

func provideFreshnessPolicy() fx.Option {
	return ProvideArtifactPolicy(freshnessPluginModule.produce, scope.WithName("plugin.freshness"))
}

// FreshnessConfig is static configuration injected into freshnessPluginModule.
type FreshnessConfig struct {
	MaxProdAge time.Duration
}

type freshnessPluginModule struct {
	fx.In

	Artifact source.Source[ArtifactEntityScope, domain.ArtifactRecord]
	Env      source.Source[EnvScope, domain.Environment]
	Now      source.Ambient[time.Time]
	Config   FreshnessConfig
}

func (m freshnessPluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	var (
		art domain.ArtifactRecord
		env domain.Environment
		now time.Time
	)
	g := source.NewGroup(ctx)
	m.Artifact.Fetch(g, s.Entity, &art)
	m.Env.Fetch(g, s.Env, &env)
	m.Now.Fetch(g, &now)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating freshness policy: %w", err)
	}
	return evaluateFreshnessPolicy(art, env, now, m.Config.MaxProdAge), nil
}

func evaluateFreshnessPolicy(
	art domain.ArtifactRecord,
	env domain.Environment,
	now time.Time,
	maxProdAge time.Duration,
) domain.PolicyVerdict {
	if env != domain.EnvProd {
		return domain.PolicyVerdict{Policy: "freshness", Passed: true, Reason: "freshness enforced in prod only"}
	}
	age := now.Sub(art.CreatedAt)
	if age > maxProdAge {
		return domain.PolicyVerdict{
			Policy: "freshness",
			Passed: false,
			Reason: fmt.Sprintf("artifact age %s exceeds max %s", age.Round(time.Minute), maxProdAge),
		}
	}
	return domain.PolicyVerdict{Policy: "freshness", Passed: true, Reason: "artifact is fresh"}
}
