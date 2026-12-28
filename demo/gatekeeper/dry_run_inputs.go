package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

// dryRunPayload is the raw JSON wire schema for POST /v1/dry-run.
// It is unexported and confined strictly to DryRunScope's boundary modules.
type dryRunPayload struct {
	Change      *dryRunChangePayload `json:"change"`
	TargetTrack string               `json:"target_track"`
}

type dryRunChangePayload struct {
	Author    string   `json:"author"`
	Artifacts []string `json:"artifacts"`
}

func dryRunBoundaryModule() fx.Option {
	return fx.Options(
		provideDryRunPayload(),
		provideDryRunAuthor(),
		provideDryRunEnv(),
		provideDryRunArtifacts(),
	)
}

func provideDryRunPayload() fx.Option {
	return fx.Provide(func() source.Source[DryRunScope, dryRunPayload] {
		return scope.Memoize(decodeDryRunPayload, scope.WithName("dryRunPayload"))
	})
}

func decodeDryRunPayload(_ context.Context, s DryRunScope) (dryRunPayload, error) {
	return wire.DecodeJSONStrict[dryRunPayload](s.Req.Body)
}

func provideDryRunAuthor() fx.Option {
	return fxscope.ProvideCase[AuthorScope](dryRunAuthorModule.produce, scope.WithName("dryRunAuthor"))
}

type dryRunAuthorModule struct {
	fx.In
	Payload source.Source[DryRunScope, dryRunPayload]
}

func (m dryRunAuthorModule) produce(ctx context.Context, s DryRunScope) (domain.AuthorHandle, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return "", err
	}
	if p.Change == nil {
		return "", fmt.Errorf("%w: missing required field change", domain.ErrInvalidRequest)
	}
	author, err := requireField("change.author", p.Change.Author)
	if err != nil {
		return "", err
	}
	return domain.AuthorHandle(author), nil
}

func provideDryRunEnv() fx.Option {
	return fxscope.ProvideCase[GateScope](dryRunEnvModule.produce, scope.WithName("dryRunEnv"))
}

type dryRunEnvModule struct {
	fx.In
	Payload source.Source[DryRunScope, dryRunPayload]
}

func (m dryRunEnvModule) produce(ctx context.Context, s DryRunScope) (domain.Environment, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return "", err
	}
	return domain.ParseEnvironment(p.TargetTrack)
}

func provideDryRunArtifacts() fx.Option {
	return fxscope.ProvideCase[GateScope](dryRunArtifactsModule.produce, scope.WithName("dryRunArtifacts"))
}

type dryRunArtifactsModule struct {
	fx.In
	Payload source.Source[DryRunScope, dryRunPayload]
}

func (m dryRunArtifactsModule) produce(ctx context.Context, s DryRunScope) ([]domain.ArtifactID, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return nil, err
	}
	if p.Change == nil {
		return nil, fmt.Errorf("%w: missing required field change", domain.ErrInvalidRequest)
	}
	return parseArtifacts("change.artifacts", p.Change.Artifacts)
}
