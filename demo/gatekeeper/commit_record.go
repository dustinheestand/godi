package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideCommitRecord() fx.Option {
	return fx.Provide(scope.Scoped(commitRecordModule.produce, scope.WithName("commitRecord")))
}

type commitRecordModule struct {
	fx.In

	SHA     source.Source[CommitPromoteScope, domain.CommitSHA]
	GitRepo *gitrepo.Client
}

func (m commitRecordModule) produce(ctx context.Context, s CommitPromoteScope) (domain.CommitRecord, error) {
	sha, err := m.SHA(ctx, s)
	if err != nil {
		return domain.CommitRecord{}, fmt.Errorf("producing commitRecord: %w", err)
	}
	rec, err := m.GitRepo.LookupCommit(ctx, sha)
	if err != nil {
		return domain.CommitRecord{}, fmt.Errorf("producing commitRecord for %q: %w", sha, err)
	}
	return rec, nil
}
