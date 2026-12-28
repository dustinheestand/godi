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

// HeaderWebhookDelivery carries the audit/ticket correlation ID on
// POST /webhooks/git-tag.
const HeaderWebhookDelivery = "X-Webhook-Delivery"

// commitWebhookPayload is the subset of fields read from a third-party git-tag
// webhook JSON payload. Unknown fields (such as repository/sender/pusher) are
// ignored via DecodeJSONPermissive.
type commitWebhookPayload struct {
	Ref        string             `json:"ref"`
	HeadCommit *commitWebhookHead `json:"head_commit"`
	Artifacts  []string           `json:"artifacts"`
}

type commitWebhookHead struct {
	ID string `json:"id"`
}

func commitPromoteBoundaryModule() fx.Option {
	return fx.Options(
		provideCommitPromotePayload(),
		provideCommitPromoteSHA(),
		provideCommitPromoteEnv(),
		provideCommitPromoteArtifacts(),
		provideCommitPromoteTicket(),
	)
}

func provideCommitPromotePayload() fx.Option {
	return fx.Provide(func() source.Source[CommitPromoteScope, commitWebhookPayload] {
		return scope.Memoize(decodeCommitPromotePayload, scope.WithName("commitPromotePayload"))
	})
}

func decodeCommitPromotePayload(_ context.Context, s CommitPromoteScope) (commitWebhookPayload, error) {
	return wire.DecodeJSONPermissive[commitWebhookPayload](s.Req.Body)
}

func provideCommitPromoteSHA() fx.Option {
	return fx.Provide(scope.Scoped(commitPromoteSHAModule.produce, scope.WithName("commitPromoteSHA")))
}

type commitPromoteSHAModule struct {
	fx.In
	Payload source.Source[CommitPromoteScope, commitWebhookPayload]
}

func (m commitPromoteSHAModule) produce(ctx context.Context, s CommitPromoteScope) (domain.CommitSHA, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return "", err
	}
	if p.HeadCommit == nil {
		return "", fmt.Errorf("%w: missing required field head_commit", domain.ErrInvalidRequest)
	}
	sha, err := requireField("head_commit.id", p.HeadCommit.ID)
	if err != nil {
		return "", err
	}
	return domain.CommitSHA(sha), nil
}

func provideCommitPromoteEnv() fx.Option {
	return fxscope.ProvideCase[GateScope](commitPromoteEnvModule.produce, scope.WithName("commitPromoteEnv"))
}

type commitPromoteEnvModule struct {
	fx.In
	Payload source.Source[CommitPromoteScope, commitWebhookPayload]
}

func (m commitPromoteEnvModule) produce(ctx context.Context, s CommitPromoteScope) (domain.Environment, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return "", err
	}
	ref := strings.TrimSpace(p.Ref)
	rest, ok := strings.CutPrefix(ref, "refs/tags/")
	if !ok {
		return "", fmt.Errorf("%w: webhook ref %q must start with refs/tags/", domain.ErrInvalidRequest, p.Ref)
	}
	envRaw, tag, ok := strings.Cut(rest, "/")
	if !ok || strings.TrimSpace(tag) == "" {
		return "", fmt.Errorf("%w: webhook ref %q must match refs/tags/<env>/<tag>", domain.ErrInvalidRequest, p.Ref)
	}
	return domain.ParseEnvironment(envRaw)
}

func provideCommitPromoteArtifacts() fx.Option {
	return fxscope.ProvideCase[GateScope](commitPromoteArtifactsModule.produce, scope.WithName("commitPromoteArtifacts"))
}

type commitPromoteArtifactsModule struct {
	fx.In
	Payload source.Source[CommitPromoteScope, commitWebhookPayload]
}

func (m commitPromoteArtifactsModule) produce(ctx context.Context, s CommitPromoteScope) ([]domain.ArtifactID, error) {
	p, err := m.Payload(ctx, s)
	if err != nil {
		return nil, err
	}
	return parseArtifacts("artifacts", p.Artifacts)
}

func provideCommitPromoteTicket() fx.Option {
	return fx.Provide(func() source.Source[CommitPromoteScope, domain.TicketID] {
		return scope.Memoize(extractCommitPromoteTicket, scope.WithName("commitPromoteTicket"))
	})
}

func extractCommitPromoteTicket(_ context.Context, s CommitPromoteScope) (domain.TicketID, error) {
	raw := ""
	if s.Req.Headers != nil {
		raw = s.Req.Headers.Get(HeaderWebhookDelivery)
	}
	ticket, err := requireField(HeaderWebhookDelivery+" header", raw)
	if err != nil {
		return "", err
	}
	return domain.TicketID(ticket), nil
}
