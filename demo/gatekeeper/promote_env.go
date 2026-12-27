package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/collab/registry"
	"github.com/dustinheestand/godi-demo/domain"
)

func providePromoteEnv() fx.Option {
	return fxscope.ProvideCase[GateScope](promoteEnvModule.produce, scope.WithName("promoteEnv"))
}

// promoteEnvModule resolves PromoteScope's target Environment: if RequestedEnv
// is populated, it returns it immediately; otherwise it lazily resolves the
// environment from the release-ticket routing table in Registry.
//
// Because all downstream modules consume source.Source[GateScope, domain.Environment]
// rather than calling s.Environment() directly, switching PromoteScope to async
// environment resolution requires zero changes to gateDecisionModule or any policy plugin.
type promoteEnvModule struct {
	fx.In

	RequestedEnv source.Source[PromoteScope, RequestedEnv]
	Ticket       source.Source[PromoteScope, domain.TicketID]
	Registry     *registry.Registry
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
	env, err := m.Registry.LookupTicketEnv(ctx, ticket)
	if err != nil {
		return "", fmt.Errorf("producing promoteEnv for ticket %q: %w", ticket, err)
	}
	return env, nil
}
