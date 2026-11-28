package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideDeploymentCheck() fx.Option {
	return fx.Options(
		fxscope.Case[EnvScope](fxscope.From(extractDeploymentEnv, scope.WithName("deploymentEnv"))),
		fxscope.From(extractDeploymentArtifacts, scope.WithName("deploymentArtifacts")),
		fxscope.Provide(deploymentCheckModule.produce, scope.WithName("deploymentCheck")),
	)
}

func extractDeploymentEnv(s DeploymentScope) (domain.Environment, error) {
	return s.Env, nil
}

func extractDeploymentArtifacts(s DeploymentScope) ([]domain.ArtifactID, error) {
	return s.Artifacts, nil
}

// deploymentCheckModule evaluates all artifacts in one DeploymentScope by
// fanning out ArtifactScope with Author pointing at the request-level Parent
// (BatchCheckScope) and Env pointing at the per-deployment scope itself.
type deploymentCheckModule struct {
	fx.In

	Env       source.Source[EnvScope, domain.Environment]
	Artifacts source.Source[DeploymentScope, []domain.ArtifactID]
	Assess    source.Source[ArtifactScope, domain.ArtifactAssessment]
}

func (m deploymentCheckModule) produce(ctx context.Context, s DeploymentScope) (domain.DeploymentCheck, error) {
	var (
		env         domain.Environment
		assessments []domain.ArtifactAssessment
	)
	g := source.NewGroup(ctx)
	m.Env.Fetch(g, s, &env)
	source.FetchFunc(g, func(ctx context.Context) ([]domain.ArtifactAssessment, error) {
		ids, err := m.Artifacts(ctx, s)
		if err != nil {
			return nil, err
		}
		return scope.Map(ctx, ids, func(id domain.ArtifactID) ArtifactScope {
			return ArtifactScope{Author: s.Parent, Env: s, Entity: ArtifactEntityScope{ID: id}}
		}, m.Assess)
	}, &assessments)
	if err := g.Wait(); err != nil {
		return domain.DeploymentCheck{}, fmt.Errorf("producing deploymentCheck: %w", err)
	}
	return buildDeploymentCheck(env, assessments), nil
}

func buildDeploymentCheck(env domain.Environment, assessments []domain.ArtifactAssessment) domain.DeploymentCheck {
	check := domain.DeploymentCheck{
		TargetEnv:   env,
		Allowed:     true,
		Assessments: assessments,
	}
	for _, a := range assessments {
		if !a.Allowed {
			check.Allowed = false
			for _, v := range a.Verdicts {
				if !v.Passed {
					check.BlockingReasons = append(check.BlockingReasons,
						fmt.Sprintf("%s [%s]: %s", a.ArtifactID, v.Policy, v.Reason))
				}
			}
		}
	}
	return check
}
