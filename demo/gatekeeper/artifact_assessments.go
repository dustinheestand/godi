package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideArtifactAssessments() fx.Option {
	return fx.Provide(scope.Scoped(artifactAssessmentsModule.produce, scope.WithName("artifactAssessments")))
}

// artifactAssessmentsModule fans out ArtifactScope evaluation across the
// request's artifact list via scope.Map. Isolating this node lets
// gateDecisionModule run the artifact/scanner fan-out concurrently with
// author/directory/git resolution in a single source.Group.
type artifactAssessmentsModule struct {
	fx.In

	Artifacts source.Source[GateScope, []domain.ArtifactID]
	Assess    source.Source[ArtifactScope, domain.ArtifactAssessment]
}

func (m artifactAssessmentsModule) produce(ctx context.Context, s GateScope) ([]domain.ArtifactAssessment, error) {
	ids, err := m.Artifacts(ctx, s)
	if err != nil {
		return nil, fmt.Errorf("producing artifactAssessments: %w", err)
	}
	assessments, err := scope.Map(ctx, ids, func(id domain.ArtifactID) ArtifactScope {
		return ArtifactScope{Author: s, Env: s, Entity: ArtifactEntityScope{ID: id}}
	}, m.Assess)
	if err != nil {
		return nil, fmt.Errorf("producing artifactAssessments: %w", err)
	}
	return assessments, nil
}
