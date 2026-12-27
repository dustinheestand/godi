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

func provideAuthorProfile() fx.Option {
	return fx.Provide(scope.Scoped(authorProfileModule.produce, scope.WithName("authorProfile")))
}

type authorProfileModule struct {
	fx.In

	Author   source.Source[AuthorScope, domain.AuthorHandle]
	Registry *registry.Registry
}

func (m authorProfileModule) produce(ctx context.Context, s AuthorScope) (domain.AuthorProfile, error) {
	handle, err := m.Author(ctx, s)
	if err != nil {
		return domain.AuthorProfile{}, fmt.Errorf("producing authorProfile: %w", err)
	}
	profile, err := m.Registry.LookupAuthor(ctx, handle)
	if err != nil {
		return domain.AuthorProfile{}, fmt.Errorf("producing authorProfile for %q: %w", handle, err)
	}
	return profile, nil
}
