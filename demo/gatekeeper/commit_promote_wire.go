package gatekeeper

import (
	"fmt"
	"strings"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
)

// HeaderWebhookDelivery carries the audit/ticket correlation ID on
// POST /webhooks/git-tag.
const HeaderWebhookDelivery = "X-Webhook-Delivery"

func commitPromoteWireModule() fx.Option {
	return fx.Options(
		fxscope.From(decodeWebhookPayload, scope.WithName("commitPromotePayload")),
		fxscope.From(extractWebhookTicket, scope.WithName("commitPromoteTicket")),
		fxscope.Map[CommitPromoteScope](parseWebhookSHA, scope.WithName("commitPromoteSHA")),
		fxscope.Case[GateScope](fxscope.Map[CommitPromoteScope](parseWebhookEnv, scope.WithName("commitPromoteEnv"))),
		fxscope.Case[GateScope](fxscope.Map[CommitPromoteScope](parseWebhookArtifacts, scope.WithName("commitPromoteArtifacts"))),
	)
}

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

func decodeWebhookPayload(s CommitPromoteScope) (commitWebhookPayload, error) {
	return wire.DecodeJSONPermissive[commitWebhookPayload](s.Req.Body)
}

func parseWebhookSHA(p commitWebhookPayload) (domain.CommitSHA, error) {
	if p.HeadCommit == nil {
		return "", fmt.Errorf("%w: missing required field head_commit", domain.ErrInvalidRequest)
	}
	sha, err := requireField("head_commit.id", p.HeadCommit.ID)
	if err != nil {
		return "", err
	}
	return domain.CommitSHA(sha), nil
}

func parseWebhookEnv(p commitWebhookPayload) (domain.Environment, error) {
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

func parseWebhookArtifacts(p commitWebhookPayload) ([]domain.ArtifactID, error) {
	return parseArtifacts("artifacts", p.Artifacts)
}

func extractWebhookTicket(s CommitPromoteScope) (domain.TicketID, error) {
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
