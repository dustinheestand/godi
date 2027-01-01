package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
)

func provideAuthorProfile() fx.Option {
	return fxscope.Provide(authorProfileModule.produce, scope.WithName("authorProfile"))
}

type authorProfileModule struct {
	fx.In

	Directory *directory.Client
}

func (m authorProfileModule) produce(ctx context.Context, s AuthorEntityScope) (domain.AuthorProfile, error) {
	profile, err := m.Directory.LookupAuthor(ctx, s.Handle)
	if err != nil {
		return domain.AuthorProfile{}, fmt.Errorf("producing authorProfile for %q: %w", s.Handle, err)
	}
	return profile, nil
}
