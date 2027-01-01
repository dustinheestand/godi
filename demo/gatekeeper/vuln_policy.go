package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideVulnPolicy() fx.Option {
	return ProvideArtifactPolicy(vulnPolicyPluginModule.produce, scope.WithName("plugin.vulnerabilities"))
}

type vulnPolicyPluginModule struct {
	fx.In

	Vulns source.Source[ArtifactEntityScope, domain.VulnReport]
	Env   source.Source[EnvScope, domain.Environment]
	Trust source.Source[AuthorScope, domain.TrustLevel]
}

func (m vulnPolicyPluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	var (
		rep   domain.VulnReport
		env   domain.Environment
		trust domain.TrustLevel
	)
	g := source.NewGroup(ctx)
	m.Vulns.Fetch(g, s.Entity, &rep)
	m.Env.Fetch(g, s.Env, &env)
	m.Trust.Fetch(g, s.Author, &trust)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating vulnerabilities policy: %w", err)
	}
	return evaluateVulnPolicy(rep, env, trust), nil
}

func evaluateVulnPolicy(rep domain.VulnReport, env domain.Environment, trust domain.TrustLevel) domain.PolicyVerdict {
	if rep.Critical > 0 {
		return domain.PolicyVerdict{
			Policy: "vulnerabilities",
			Passed: false,
			Reason: fmt.Sprintf("%d critical vulnerabilities found", rep.Critical),
		}
	}
	if env == domain.EnvProd {
		maxHigh := 0
		if trust == domain.TrustMaintainer {
			maxHigh = 1
		}
		if rep.High > maxHigh {
			return domain.PolicyVerdict{
				Policy: "vulnerabilities",
				Passed: false,
				Reason: fmt.Sprintf("%d high vulnerabilities exceed prod limit %d for %s", rep.High, maxHigh, trust),
			}
		}
	}
	return domain.PolicyVerdict{Policy: "vulnerabilities", Passed: true, Reason: "within vulnerability threshold"}
}
