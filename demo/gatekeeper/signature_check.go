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

func provideSignatureCheck() fx.Option {
	return fx.Provide(scope.Scoped(signatureCheckModule.produce, scope.WithName("signatureCheck")))
}

// signatureCheckModule isolates filesystem key loading and Ed25519 verification
// into a memoized ArtifactEntityScope data node so signaturePluginModule
// remains a pure policy function and repeated artifacts verify once per request.
type signatureCheckModule struct {
	fx.In

	Artifact source.Source[ArtifactEntityScope, domain.ArtifactRecord]
	Keystore *keystore.Store
}

func (m signatureCheckModule) produce(ctx context.Context, s ArtifactEntityScope) (domain.SignatureCheck, error) {
	art, err := m.Artifact(ctx, s)
	if err != nil {
		return domain.SignatureCheck{}, fmt.Errorf("producing signatureCheck: %w", err)
	}
	if art.KeyID == "" || art.Signature == "" {
		return domain.SignatureCheck{State: domain.SignatureUnsigned}, nil
	}

	valid, err := m.Keystore.VerifyDigest(ctx, art.KeyID, art.Digest, art.Signature)
	if err != nil {
		if errors.Is(err, keystore.ErrUnknownKey) {
			return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureUntrustedKey}, nil
		}
		return domain.SignatureCheck{}, fmt.Errorf("producing signatureCheck for %q: %w", art.ID, err)
	}
	if !valid {
		return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureInvalid}, nil
	}
	return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureValid}, nil
}
