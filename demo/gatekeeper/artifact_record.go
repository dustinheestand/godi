package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/collab/registry"
	"github.com/dustinheestand/godi-demo/domain"
)

func provideArtifactRecord() fx.Option {
	return fx.Provide(scope.Scoped(artifactRecordModule.produce, scope.WithName("artifactRecord")))
}

type artifactRecordModule struct {
	fx.In

	ArtifactID source.Source[ArtifactScope, domain.ArtifactID]
	Registry   *registry.Registry
}

func (m artifactRecordModule) produce(ctx context.Context, s ArtifactScope) (domain.ArtifactRecord, error) {
	id, err := m.ArtifactID(ctx, s)
	if err != nil {
		return domain.ArtifactRecord{}, fmt.Errorf("producing artifactRecord: %w", err)
	}
	rec, err := m.Registry.LookupArtifact(ctx, id)
	if err != nil {
		return domain.ArtifactRecord{}, fmt.Errorf("producing artifactRecord for %q: %w", id, err)
	}
	return rec, nil
}
