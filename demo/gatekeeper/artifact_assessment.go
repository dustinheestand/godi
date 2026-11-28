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

func provideArtifactAssessment() fx.Option {
	return fx.Provide(scope.Scoped(artifactAssessmentModule.produce, scope.WithName("artifactAssessment")))
}

type artifactAssessmentModule struct {
	fx.In

	Artifact source.Source[ArtifactEntityScope, domain.ArtifactRecord]
	Policies source.Sources[ArtifactScope, domain.PolicyVerdict] `group:"artifact_policies"`
}

func (m artifactAssessmentModule) produce(ctx context.Context, s ArtifactScope) (domain.ArtifactAssessment, error) {
	var (
		art      domain.ArtifactRecord
		verdicts []domain.PolicyVerdict
	)
	g := source.NewGroup(ctx)
	m.Artifact.Fetch(g, s.Entity, &art)
	m.Policies.Fetch(g, s, &verdicts)
	if err := g.Wait(); err != nil {
		return domain.ArtifactAssessment{}, fmt.Errorf("producing artifactAssessment: %w", err)
	}
	return buildArtifactAssessment(art, verdicts), nil
}

func buildArtifactAssessment(art domain.ArtifactRecord, verdicts []domain.PolicyVerdict) domain.ArtifactAssessment {
	slices.SortFunc(verdicts, func(a, b domain.PolicyVerdict) int {
		return cmp.Compare(a.Policy, b.Policy)
	})
	allowed := !slices.ContainsFunc(verdicts, func(v domain.PolicyVerdict) bool {
		return !v.Passed
	})
	return domain.ArtifactAssessment{
		ArtifactID: art.ID,
		Digest:     art.Digest,
		Verdicts:   verdicts,
		Allowed:    allowed,
	}
}
