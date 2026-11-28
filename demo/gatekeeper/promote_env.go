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

func providePromoteEnv() fx.Option {
	return fxscope.Case[GateScope](fxscope.Provide(promoteEnvModule.produce, scope.WithName("promoteEnv")))
}

// promoteEnvModule resolves PromoteScope's target Environment: if RequestedEnv
// is populated, it returns it immediately; otherwise it lazily queries the
// Directory service's release-ticket routing endpoint over HTTP+JSON.
type promoteEnvModule struct {
	fx.In

	RequestedEnv source.Source[PromoteScope, RequestedEnv]
	Ticket       source.Source[PromoteScope, domain.TicketID]
	Directory    *directory.Client
}

func (m promoteEnvModule) produce(ctx context.Context, s PromoteScope) (domain.Environment, error) {
	reqEnv, err := m.RequestedEnv(ctx, s)
	if err != nil {
		return "", fmt.Errorf("producing promoteEnv: %w", err)
	}
	if reqEnv != "" {
		return domain.Environment(reqEnv), nil
	}
	ticket, err := m.Ticket(ctx, s)
	if err != nil {
		return "", fmt.Errorf("producing promoteEnv: %w", err)
	}
	env, err := m.Directory.LookupTicketEnv(ctx, ticket)
	if err != nil {
		return "", fmt.Errorf("producing promoteEnv for ticket %q: %w", ticket, err)
	}
	return env, nil
}
