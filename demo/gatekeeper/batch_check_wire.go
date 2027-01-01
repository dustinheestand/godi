package gatekeeper

import (
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
)

func batchCheckWireModule() fx.Option {
	return fx.Options(
		fxscope.From(decodeBatchCheckPayload, scope.WithName("batchCheckPayload")),
		fxscope.Case[AuthorScope](fxscope.Map[BatchCheckScope](parseBatchCheckAuthor, scope.WithName("batchCheckAuthor"))),
		fxscope.Map[BatchCheckScope](parseBatchDeployments, scope.WithName("batchCheckDeployments")),
	)
}

type batchCheckPayload struct {
	Author      string                    `json:"author"`
	Deployments []batchDeploymentPayload  `json:"deployments"`
}

type batchDeploymentPayload struct {
	Env       string   `json:"env"`
	Artifacts []string `json:"artifacts"`
}

func decodeBatchCheckPayload(s BatchCheckScope) (batchCheckPayload, error) {
	return wire.DecodeJSONStrict[batchCheckPayload](s.Req.Body)
}

func parseBatchCheckAuthor(p batchCheckPayload) (domain.AuthorHandle, error) {
	author, err := requireField("author", p.Author)
	if err != nil {
		return "", err
	}
	return domain.AuthorHandle(author), nil
}

func parseBatchDeployments(p batchCheckPayload) ([]DeploymentTarget, error) {
	if len(p.Deployments) == 0 {
		return nil, fmt.Errorf("%w: deployments must contain at least one target", domain.ErrInvalidRequest)
	}
	out := make([]DeploymentTarget, len(p.Deployments))
	for i, dep := range p.Deployments {
		env, err := domain.ParseEnvironment(dep.Env)
		if err != nil {
			return nil, fmt.Errorf("deployments[%d].env: %w", i, err)
		}
		artifacts, err := parseArtifacts(fmt.Sprintf("deployments[%d].artifacts", i), dep.Artifacts)
		if err != nil {
			return nil, err
		}
		out[i] = DeploymentTarget{
			Env:       env,
			Artifacts: artifacts,
		}
	}
	return out, nil
}
