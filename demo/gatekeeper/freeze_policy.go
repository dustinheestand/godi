package gatekeeper

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

func provideFreezeWindowPolicy() fx.Option {
	return ProvideArtifactPolicy(freezeWindowPluginModule.produce, scope.WithName("plugin.freeze-window"))
}

// FreezeWindowConfig optionally defines a production deployment freeze window.
// When zero-valued (not supplied in fx), no freeze is active.
type FreezeWindowConfig struct {
	Start  time.Time
	End    time.Time
	Reason string
}

type freezeWindowPluginModule struct {
	fx.In

	Env    source.Source[GateScope, domain.Environment]
	Trust  source.Source[AuthorScope, domain.TrustLevel]
	Caller source.Ambient[domain.Caller]
	Now    source.Ambient[time.Time]
	Config FreezeWindowConfig `optional:"true"`
}

func (m freezeWindowPluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	var (
		env    domain.Environment
		trust  domain.TrustLevel
		caller domain.Caller
		now    time.Time
	)
	g := source.NewGroup(ctx)
	m.Env.Fetch(g, s.Parent, &env)
	m.Trust.Fetch(g, s.Parent, &trust)
	m.Caller.Fetch(g, &caller)
	m.Now.Fetch(g, &now)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating freeze-window policy: %w", err)
	}
	return evaluateFreezeWindow(env, trust, caller, now, m.Config), nil
}

func evaluateFreezeWindow(
	env domain.Environment,
	trust domain.TrustLevel,
	caller domain.Caller,
	now time.Time,
	cfg FreezeWindowConfig,
) domain.PolicyVerdict {
	if env != domain.EnvProd || cfg.Start.IsZero() || now.Before(cfg.Start) || !now.Before(cfg.End) {
		return domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"}
	}
	if trust == domain.TrustMaintainer && caller.Team == "oncall" {
		return domain.PolicyVerdict{
			Policy: "freeze-window",
			Passed: true,
			Reason: "emergency freeze override granted for oncall maintainer",
		}
	}
	reason := cfg.Reason
	if reason == "" {
		reason = "production freeze active"
	}
	return domain.PolicyVerdict{
		Policy: "freeze-window",
		Passed: false,
		Reason: fmt.Sprintf("%s (requires maintainer trust and oncall caller, got %s/%s)", reason, trust, caller.Team),
	}
}
