package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

func provideGateDecision() fx.Option {
	return fx.Provide(scope.Scoped(gateDecisionModule.produce, scope.WithName("gateDecision")))
}

type gateDecisionModule struct {
	fx.In

	Author    source.Source[AuthorScope, domain.AuthorHandle]
	Trust     source.Source[AuthorScope, domain.TrustLevel]
	Env       source.Source[GateScope, domain.Environment]
	Artifacts source.Source[GateScope, []domain.ArtifactID]
	Caller    source.Ambient[domain.Caller]
	Assess    source.Source[ArtifactScope, domain.ArtifactAssessment]
}

func (m gateDecisionModule) produce(ctx context.Context, s GateScope) (domain.GateDecision, error) {
	var (
		author    domain.AuthorHandle
		trust     domain.TrustLevel
		env       domain.Environment
		artifacts []domain.ArtifactID
		caller    domain.Caller
	)
	g := source.NewGroup(ctx)
	m.Author.Fetch(g, s, &author)
	m.Trust.Fetch(g, s, &trust)
	m.Env.Fetch(g, s, &env)
	m.Artifacts.Fetch(g, s, &artifacts)
	m.Caller.Fetch(g, &caller)
	if err := g.Wait(); err != nil {
		return domain.GateDecision{}, fmt.Errorf("producing gateDecision: %w", err)
	}

	assessments, err := scope.Map(ctx, artifacts, func(id domain.ArtifactID) ArtifactScope {
		return ArtifactScope{Parent: s, ArtifactID: id}
	}, m.Assess)
	if err != nil {
		return domain.GateDecision{}, fmt.Errorf("assessing artifacts for gateDecision: %w", err)
	}

	return buildGateDecision(author, trust, env, caller, assessments), nil
}

func buildGateDecision(
	author domain.AuthorHandle,
	trust domain.TrustLevel,
	env domain.Environment,
	caller domain.Caller,
	assessments []domain.ArtifactAssessment,
) domain.GateDecision {
	decision := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      env,
		Initiator:      author,
		InitiatorTrust: trust,
		RequestedBy:    caller,
		Assessments:    assessments,
	}
	if trust == domain.TrustUntrusted && env == domain.EnvProd {
		decision.Allowed = false
		decision.BlockingReasons = append(decision.BlockingReasons,
			fmt.Sprintf("author %q has untrusted standing for prod", author))
	}
	for _, a := range assessments {
		if !a.Allowed {
			decision.Allowed = false
			for _, v := range a.Verdicts {
				if !v.Passed {
					decision.BlockingReasons = append(decision.BlockingReasons,
						fmt.Sprintf("%s [%s]: %s", a.ArtifactID, v.Policy, v.Reason))
				}
			}
		}
	}
	return decision
}
