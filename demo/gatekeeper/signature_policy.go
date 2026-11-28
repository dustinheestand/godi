package gatekeeper

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideSignaturePolicy() fx.Option {
	return ProvideArtifactPolicy(signaturePluginModule.produce, scope.WithName("plugin.signature"))
}

// signaturePluginModule is a pure policy plugin consuming the memoized
// SignatureCheck result (zero I/O collaborator dependencies).
type signaturePluginModule struct {
	fx.In

	SigCheck source.Source[ArtifactEntityScope, domain.SignatureCheck]
	Env      source.Source[EnvScope, domain.Environment]
	Trust    source.Source[AuthorScope, domain.TrustLevel]
}

func (m signaturePluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	var (
		sig   domain.SignatureCheck
		env   domain.Environment
		trust domain.TrustLevel
	)
	g := source.NewGroup(ctx)
	m.SigCheck.Fetch(g, s.Entity, &sig)
	m.Env.Fetch(g, s.Env, &env)
	m.Trust.Fetch(g, s.Author, &trust)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating signature policy: %w", err)
	}
	return evaluateSignaturePolicy(sig, env, trust), nil
}

func evaluateSignaturePolicy(sig domain.SignatureCheck, env domain.Environment, trust domain.TrustLevel) domain.PolicyVerdict {
	switch sig.State {
	case domain.SignatureValid:
		return domain.PolicyVerdict{
			Policy: "signature",
			Passed: true,
			Reason: fmt.Sprintf("verified ed25519 signature by key %q", sig.KeyID),
		}
	case domain.SignatureUntrustedKey:
		return domain.PolicyVerdict{
			Policy: "signature",
			Passed: false,
			Reason: fmt.Sprintf("untrusted signing key %q", sig.KeyID),
		}
	case domain.SignatureInvalid:
		return domain.PolicyVerdict{
			Policy: "signature",
			Passed: false,
			Reason: fmt.Sprintf("invalid ed25519 signature for key %q", sig.KeyID),
		}
	default:
		if env == domain.EnvProd {
			return domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "prod requires signed artifacts"}
		}
		if env == domain.EnvStaging && trust < domain.TrustMaintainer {
			return domain.PolicyVerdict{
				Policy: "signature",
				Passed: false,
				Reason: fmt.Sprintf("unsigned staging release requires maintainer trust (have %s)", trust),
			}
		}
		return domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "unsigned allowed in " + string(env)}
	}
}
