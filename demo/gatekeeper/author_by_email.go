package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideAuthorByEmail() fx.Option {
	return fxscope.ProvideCase[AuthorScope](authorByEmailModule.produce, scope.WithName("authorByEmail"))
}

type authorByEmailModule struct {
	fx.In

	Commit    source.Source[CommitPromoteScope, domain.CommitRecord]
	Directory *directory.Client
}

func (m authorByEmailModule) produce(ctx context.Context, s CommitPromoteScope) (domain.AuthorHandle, error) {
	rec, err := m.Commit(ctx, s)
	if err != nil {
		return "", fmt.Errorf("producing authorByEmail: %w", err)
	}
	handle, err := m.Directory.LookupAuthorByEmail(ctx, rec.AuthorEmail)
	if err != nil {
		return "", fmt.Errorf("producing authorByEmail for %q: %w", rec.AuthorEmail, err)
	}
	return handle, nil
}
