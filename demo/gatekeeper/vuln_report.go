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

func provideVulnReport() fx.Option {
	return fx.Provide(scope.Scoped(vulnReportModule.produce, scope.WithName("vulnReport")))
}

type vulnReportModule struct {
	fx.In

	Artifact source.Source[ArtifactScope, domain.ArtifactRecord]
	Registry *registry.Registry
}

func (m vulnReportModule) produce(ctx context.Context, s ArtifactScope) (domain.VulnReport, error) {
	art, err := m.Artifact(ctx, s)
	if err != nil {
		return domain.VulnReport{}, fmt.Errorf("producing vulnReport: %w", err)
	}
	rep, err := m.Registry.LookupVulnReport(ctx, art.Digest)
	if err != nil {
		return domain.VulnReport{}, fmt.Errorf("producing vulnReport for digest %q: %w", art.Digest, err)
	}
	return rep, nil
}
