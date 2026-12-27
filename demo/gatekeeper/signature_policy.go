package gatekeeper

import (
	"context"
	"errors"
	"fmt"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

func provideSignaturePolicy() fx.Option {
	return ProvideArtifactPolicy(signaturePluginModule.produce, scope.WithName("plugin.signature"))
}

type signaturePluginModule struct {
	fx.In

	Artifact source.Source[ArtifactScope, domain.ArtifactRecord]
	Env      source.Source[GateScope, domain.Environment]
	Trust    source.Source[AuthorScope, domain.TrustLevel]
	Keystore *keystore.Store
}

func (m signaturePluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	var (
		art   domain.ArtifactRecord
		env   domain.Environment
		trust domain.TrustLevel
	)
	g := source.NewGroup(ctx)
	m.Artifact.Fetch(g, s, &art)
	m.Env.Fetch(g, s.Parent, &env)
	m.Trust.Fetch(g, s.Parent, &trust)
	if err := g.Wait(); err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating signature policy: %w", err)
	}

	if art.KeyID != "" && art.Signature != "" {
		valid, err := m.Keystore.VerifyDigest(ctx, art.KeyID, art.Digest, art.Signature)
		if err != nil {
			if errors.Is(err, keystore.ErrUnknownKey) {
				return domain.PolicyVerdict{
					Policy: "signature",
					Passed: false,
					Reason: fmt.Sprintf("untrusted signing key %q", art.KeyID),
				}, nil
			}
			return domain.PolicyVerdict{}, fmt.Errorf("evaluating signature policy: %w", err)
		}
		if !valid {
			return domain.PolicyVerdict{
				Policy: "signature",
				Passed: false,
				Reason: fmt.Sprintf("invalid ed25519 signature for key %q", art.KeyID),
			}, nil
		}
		return domain.PolicyVerdict{
			Policy: "signature",
			Passed: true,
			Reason: fmt.Sprintf("verified ed25519 signature by key %q", art.KeyID),
		}, nil
	}

	return evaluateUnsignedPolicy(env, trust), nil
}

func evaluateUnsignedPolicy(env domain.Environment, trust domain.TrustLevel) domain.PolicyVerdict {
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
