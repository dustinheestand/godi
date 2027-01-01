package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideBatchCheck() fx.Option {
	return fx.Provide(scope.Scoped(batchCheckModule.produce, scope.WithName("batchCheck")))
}

// batchCheckModule concurrently resolves the single request-level author,
// trust level, and caller alongside a scope.Map fan-out over DeploymentScope.
// Because AuthorScope nodes stay rooted on BatchCheckScope, Directory author
// lookups execute once across all deployments and artifacts in the batch.
type batchCheckModule struct {
	fx.In

	Author  source.Source[AuthorScope, domain.AuthorHandle]
	Trust   source.Source[AuthorScope, domain.TrustLevel]
	Caller  source.Ambient[domain.Caller]
	Targets source.Source[BatchCheckScope, []DeploymentTarget]
	Check   source.Source[DeploymentScope, domain.DeploymentCheck]
}

func (m batchCheckModule) produce(ctx context.Context, s BatchCheckScope) (domain.BatchCheckResult, error) {
	var (
		author      domain.AuthorHandle
		trust       domain.TrustLevel
		caller      domain.Caller
		deployments []domain.DeploymentCheck
	)
	g := source.NewGroup(ctx)
	m.Author.Fetch(g, s, &author)
	m.Trust.Fetch(g, s, &trust)
	m.Caller.Fetch(g, &caller)
	source.FetchFunc(g, func(ctx context.Context) ([]domain.DeploymentCheck, error) {
		targets, err := m.Targets(ctx, s)
		if err != nil {
			return nil, err
		}
		return scope.Map(ctx, targets, func(t DeploymentTarget) DeploymentScope {
			return DeploymentScope{Parent: s, Env: t.Env, Artifacts: t.Artifacts}
		}, m.Check)
	}, &deployments)
	if err := g.Wait(); err != nil {
		return domain.BatchCheckResult{}, fmt.Errorf("producing batchCheck: %w", err)
	}
	return buildBatchCheckResult(author, trust, caller, deployments), nil
}

func buildBatchCheckResult(
	author domain.AuthorHandle,
	trust domain.TrustLevel,
	caller domain.Caller,
	deployments []domain.DeploymentCheck,
) domain.BatchCheckResult {
	res := domain.BatchCheckResult{
		Allowed:        true,
		Initiator:      author,
		InitiatorTrust: trust,
		RequestedBy:    caller,
		Deployments:    deployments,
	}
	for _, d := range deployments {
		if !d.Allowed {
			res.Allowed = false
		}
	}
	return res
}
