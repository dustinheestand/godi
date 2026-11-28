package gatekeeper

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideGateDecision() fx.Option {
	return fx.Provide(scope.Scoped(gateDecisionModule.produce, scope.WithName("gateDecision")))
}

// gateDecisionModule concurrently gathers request metadata, request-level
// gate_policies verdicts, and per-artifact assessments in a single source.Group,
// then aggregates them deterministically into a GateDecision.
type gateDecisionModule struct {
	fx.In

	Author       source.Source[AuthorScope, domain.AuthorHandle]
	Trust        source.Source[AuthorScope, domain.TrustLevel]
	Env          source.Source[GateScope, domain.Environment]
	Caller       source.Ambient[domain.Caller]
	GatePolicies source.Sources[GateScope, domain.PolicyVerdict] `group:"gate_policies"`
	Assessments  source.Source[GateScope, []domain.ArtifactAssessment]
}

func (m gateDecisionModule) produce(ctx context.Context, s GateScope) (domain.GateDecision, error) {
	var (
		author       domain.AuthorHandle
		trust        domain.TrustLevel
		env          domain.Environment
		caller       domain.Caller
		gateVerdicts []domain.PolicyVerdict
		assessments  []domain.ArtifactAssessment
	)
	g := source.NewGroup(ctx)
	m.Author.Fetch(g, s, &author)
	m.Trust.Fetch(g, s, &trust)
	m.Env.Fetch(g, s, &env)
	m.Caller.Fetch(g, &caller)
	m.GatePolicies.Fetch(g, s, &gateVerdicts)
	m.Assessments.Fetch(g, s, &assessments)
	if err := g.Wait(); err != nil {
		return domain.GateDecision{}, fmt.Errorf("producing gateDecision: %w", err)
	}

	return buildGateDecision(author, trust, env, caller, gateVerdicts, assessments), nil
}

func buildGateDecision(
	author domain.AuthorHandle,
	trust domain.TrustLevel,
	env domain.Environment,
	caller domain.Caller,
	gateVerdicts []domain.PolicyVerdict,
	assessments []domain.ArtifactAssessment,
) domain.GateDecision {
	slices.SortFunc(gateVerdicts, func(a, b domain.PolicyVerdict) int {
		return cmp.Compare(a.Policy, b.Policy)
	})

	decision := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      env,
		Initiator:      author,
		InitiatorTrust: trust,
		RequestedBy:    caller,
		GateVerdicts:   gateVerdicts,
		Assessments:    assessments,
	}
	for _, v := range gateVerdicts {
		if !v.Passed {
			decision.Allowed = false
			decision.BlockingReasons = append(decision.BlockingReasons,
				fmt.Sprintf("[%s]: %s", v.Policy, v.Reason))
		}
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
