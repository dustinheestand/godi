package gatekeeper

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideFreezeWindowPolicy() fx.Option {
	return ProvideGatePolicy(freezeWindowPluginModule.produce, scope.WithName("plugin.freeze-window"))
}

// freezeWindowPluginModule is a request-level gate policy (GateScope) evaluated
// once per incoming release request rather than repeated per artifact.
type freezeWindowPluginModule struct {
	fx.In

	Env    source.Source[GateScope, domain.Environment]
	Trust  source.Source[AuthorScope, domain.TrustLevel]
	Freeze source.Source[GateScope, domain.FreezeWindow]
	Caller source.Ambient[domain.Caller]
	Now    source.Ambient[time.Time]
}

func (m freezeWindowPluginModule) produce(ctx context.Context, s GateScope) (domain.PolicyVerdict, error) {
	var (
		env    domain.Environment
		trust  domain.TrustLevel
		freeze domain.FreezeWindow
		caller domain.Caller
		now    time.Time
	)
	g := source.NewGroup(ctx)
	m.Env.Fetch(g, s, &env)
	m.Trust.Fetch(g, s, &trust)
	m.Freeze.Fetch(g, s, &freeze)
	m.Caller.Fetch(g, &caller)
	m.Now.Fetch(g, &now)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating freeze-window policy: %w", err)
	}
	return evaluateFreezeWindow(env, trust, caller, now, freeze), nil
}

func evaluateFreezeWindow(
	env domain.Environment,
	trust domain.TrustLevel,
	caller domain.Caller,
	now time.Time,
	w domain.FreezeWindow,
) domain.PolicyVerdict {
	if env != domain.EnvProd || w.Start.IsZero() || now.Before(w.Start) || !now.Before(w.End) {
		return domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"}
	}
	if trust == domain.TrustMaintainer && caller.Team == "oncall" {
		return domain.PolicyVerdict{
			Policy: "freeze-window",
			Passed: true,
			Reason: "emergency freeze override granted for oncall maintainer",
		}
	}
	reason := w.Reason
	if reason == "" {
		reason = "production freeze active"
	}
	return domain.PolicyVerdict{
		Policy: "freeze-window",
		Passed: false,
		Reason: fmt.Sprintf("%s (requires maintainer trust and oncall caller, got %s/%s)", reason, trust, caller.Team),
	}
}
