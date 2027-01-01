package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideCommitAuthor() fx.Option {
	return fxscope.Case[AuthorScope](fxscope.Provide(commitAuthorModule.produce, scope.WithName("commitAuthor")))
}

// commitAuthorModule resolves a git-tag webhook's commit SHA into a domain
// AuthorHandle by looking up the commit's author email in git and mapping that
// email through the Directory service. Because CommitRecord has no other
// consumer yet, keeping both tightly coupled hops in one Source avoids extra
// indirection while still testing cleanly against gitrepotest and directorytest.
type commitAuthorModule struct {
	fx.In

	SHA       source.Source[CommitPromoteScope, domain.CommitSHA]
	GitRepo   *gitrepo.Client
	Directory *directory.Client
}

func (m commitAuthorModule) produce(ctx context.Context, s CommitPromoteScope) (domain.AuthorHandle, error) {
	sha, err := m.SHA(ctx, s)
	if err != nil {
		return "", fmt.Errorf("producing commitAuthor: %w", err)
	}
	rec, err := m.GitRepo.LookupCommit(ctx, sha)
	if err != nil {
		return "", fmt.Errorf("producing commitAuthor for commit %q: %w", sha, err)
	}
	handle, err := m.Directory.LookupAuthorByEmail(ctx, rec.AuthorEmail)
	if err != nil {
		return "", fmt.Errorf("producing commitAuthor for %q: %w", rec.AuthorEmail, err)
	}
	return handle, nil
}
