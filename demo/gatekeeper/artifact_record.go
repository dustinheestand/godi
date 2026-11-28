package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideArtifactRecord() fx.Option {
	return fx.Provide(scope.Scoped(artifactRecordModule.produce, scope.WithName("artifactRecord")))
}

type artifactRecordModule struct {
	fx.In

	ArtifactID source.Source[ArtifactEntityScope, domain.ArtifactID]
	Artifacts  *artifacts.Client
}

func (m artifactRecordModule) produce(ctx context.Context, s ArtifactEntityScope) (domain.ArtifactRecord, error) {
	id, err := m.ArtifactID(ctx, s)
	if err != nil {
		return domain.ArtifactRecord{}, fmt.Errorf("producing artifactRecord: %w", err)
	}
	rec, err := m.Artifacts.LookupArtifact(ctx, id)
	if err != nil {
		return domain.ArtifactRecord{}, fmt.Errorf("producing artifactRecord for %q: %w", id, err)
	}
	return rec, nil
}
