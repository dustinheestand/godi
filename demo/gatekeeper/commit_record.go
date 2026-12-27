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

func provideCommitRecord() fx.Option {
	return fx.Provide(scope.Scoped(commitRecordModule.produce, scope.WithName("commitRecord")))
}

type commitRecordModule struct {
	fx.In

	SHA      source.Source[CommitPromoteScope, domain.CommitSHA]
	Registry *registry.Registry
}

func (m commitRecordModule) produce(ctx context.Context, s CommitPromoteScope) (domain.CommitRecord, error) {
	sha, err := m.SHA(ctx, s)
	if err != nil {
		return domain.CommitRecord{}, fmt.Errorf("producing commitRecord: %w", err)
	}
	rec, err := m.Registry.LookupCommit(ctx, sha)
	if err != nil {
		return domain.CommitRecord{}, fmt.Errorf("producing commitRecord for %q: %w", sha, err)
	}
	return rec, nil
}
