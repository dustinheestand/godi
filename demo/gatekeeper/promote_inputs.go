package gatekeeper

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

// PathParamTicketID is the URL path parameter name on
// POST /v1/releases/{ticket_id}/promote.
const PathParamTicketID = "ticket_id"

// promotePayload is the raw JSON wire schema for
// POST /v1/releases/{ticket_id}/promote.
type promotePayload struct {
	Release     *promoteReleasePayload     `json:"release"`
	Destination *promoteDestinationPayload `json:"destination"`
}

type promoteReleasePayload struct {
	Initiator string                `json:"initiator"`
	Bundle    *promoteBundlePayload `json:"bundle"`
}

type promoteBundlePayload struct {
	Refs []string `json:"refs"`
}

type promoteDestinationPayload struct {
	Env string `json:"env"`
}

func promoteBoundaryModule() fx.Option {
	return fx.Options(
		providePromotePayload(),
		providePromoteAuthor(),
		providePromoteArtifacts(),
		providePromoteRequestedEnv(),
		providePromoteTicket(),
	)
}

func providePromotePayload() fx.Option {
	return fx.Provide(func() source.Source[PromoteScope, promotePayload] {
		return scope.Memoize(decodePromotePayload, scope.WithName("promotePayload"))
	})
}

func decodePromotePayload(_ context.Context, s PromoteScope) (promotePayload, error) {
	return wire.DecodeJSONStrict[promotePayload](s.Req.Body)
}

func providePromoteAuthor() fx.Option {
	return fxscope.ProvideCase[AuthorScope](promoteAuthorModule.produce, scope.WithName("promoteAuthor"))
}

type promoteAuthorModule struct {
	fx.In
	Payload source.Source[PromoteScope, promotePayload]
}

func (m promoteAuthorModule) produce(ctx context.Context, s PromoteScope) (domain.AuthorHandle, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return "", err
	}
	if p.Release == nil {
		return "", fmt.Errorf("%w: missing required field release", domain.ErrInvalidRequest)
	}
	initiator, err := requireField("release.initiator", p.Release.Initiator)
	if err != nil {
		return "", err
	}
	return domain.AuthorHandle(initiator), nil
}

func providePromoteArtifacts() fx.Option {
	return fxscope.ProvideCase[GateScope](promoteArtifactsModule.produce, scope.WithName("promoteArtifacts"))
}

type promoteArtifactsModule struct {
	fx.In
	Payload source.Source[PromoteScope, promotePayload]
}

func (m promoteArtifactsModule) produce(ctx context.Context, s PromoteScope) ([]domain.ArtifactID, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return nil, err
	}
	if p.Release == nil || p.Release.Bundle == nil {
		return nil, fmt.Errorf("%w: missing required field release.bundle", domain.ErrInvalidRequest)
	}
	return parseArtifacts("release.bundle.refs", p.Release.Bundle.Refs)
}

func providePromoteRequestedEnv() fx.Option {
	return fx.Provide(scope.Scoped(promoteRequestedEnvModule.produce, scope.WithName("promoteRequestedEnv")))
}

type promoteRequestedEnvModule struct {
	fx.In
	Payload source.Source[PromoteScope, promotePayload]
}

func (m promoteRequestedEnvModule) produce(ctx context.Context, s PromoteScope) (RequestedEnv, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return "", err
	}
	if p.Destination == nil || strings.TrimSpace(p.Destination.Env) == "" {
		return "", nil
	}
	env, err := domain.ParseEnvironment(p.Destination.Env)
	if err != nil {
		return "", err
	}
	return RequestedEnv(env), nil
}

func providePromoteTicket() fx.Option {
	return fx.Provide(func() source.Source[PromoteScope, domain.TicketID] {
		return scope.Memoize(extractPromoteTicket, scope.WithName("promoteTicket"))
	})
}

func extractPromoteTicket(_ context.Context, s PromoteScope) (domain.TicketID, error) {
	raw := ""
	if s.Req.Path != nil {
		raw = s.Req.Path[PathParamTicketID]
	}
	ticket, err := requireField(PathParamTicketID+" path parameter", raw)
	if err != nil {
		return "", err
	}
	return domain.TicketID(ticket), nil
}
