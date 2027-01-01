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

// PathParamTicketID is the URL path parameter name on
// POST /v1/releases/{ticket_id}/promote.
const PathParamTicketID = "ticket_id"

func promoteWireModule() fx.Option {
	return fx.Options(
		fxscope.From(decodePromotePayload, scope.WithName("promotePayload")),
		fxscope.From(extractPromoteTicket, scope.WithName("promoteTicket")),
		fxscope.Case[AuthorScope](fxscope.Map[PromoteScope](parsePromoteAuthor, scope.WithName("promoteAuthor"))),
		fxscope.Case[GateScope](fxscope.Map[PromoteScope](parsePromoteArtifacts, scope.WithName("promoteArtifacts"))),
		fxscope.Map[PromoteScope](parsePromoteRequestedEnv, scope.WithName("promoteRequestedEnv")),
	)
}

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

func decodePromotePayload(s PromoteScope) (promotePayload, error) {
	return wire.DecodeJSONStrict[promotePayload](s.Req.Body)
}

func parsePromoteAuthor(p promotePayload) (domain.AuthorHandle, error) {
	if p.Release == nil {
		return "", fmt.Errorf("%w: missing required field release", domain.ErrInvalidRequest)
	}
	initiator, err := requireField("release.initiator", p.Release.Initiator)
	if err != nil {
		return "", err
	}
	return domain.AuthorHandle(initiator), nil
}

func parsePromoteArtifacts(p promotePayload) ([]domain.ArtifactID, error) {
	if p.Release == nil || p.Release.Bundle == nil {
		return nil, fmt.Errorf("%w: missing required field release.bundle", domain.ErrInvalidRequest)
	}
	return parseArtifacts("release.bundle.refs", p.Release.Bundle.Refs)
}

func parsePromoteRequestedEnv(p promotePayload) (RequestedEnv, error) {
	if p.Destination == nil || strings.TrimSpace(p.Destination.Env) == "" {
		return "", nil
	}
	env, err := domain.ParseEnvironment(p.Destination.Env)
	if err != nil {
		return "", err
	}
	return RequestedEnv(env), nil
}

func extractPromoteTicket(s PromoteScope) (domain.TicketID, error) {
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
