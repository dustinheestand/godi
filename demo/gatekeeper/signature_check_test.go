package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type signatureCheckController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
	keystore    *keystoretest.Controller
}

func setUpSignatureCheck(t *testing.T, scopeToken ArtifactEntityScope) (
	source.Source[ArtifactEntityScope, domain.SignatureCheck],
	*signatureCheckController,
) {
	t.Helper()
	ksMod, ksCtrl := keystoretest.Module(t)
	ctrl := &signatureCheckController{keystore: ksCtrl}
	sut := buildWithFx[source.Source[ArtifactEntityScope, domain.SignatureCheck]](t,
		provideSignatureCheck(),
		ksMod,
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.artifact, &ctrl.artifactErr)),
	)
	return sut, ctrl
}

func TestSignatureCheckSource_classifiesSignatureOutcomes(t *testing.T) {
	scopeToken := ArtifactEntityScope{}

	t.Run("unsigned when key or signature absent", func(t *testing.T) {
		sut, ctrl := setUpSignatureCheck(t, scopeToken)
		ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:abc"}

		ctx := scope.Enter(t.Context(), scopeToken)
		got, err := sut(ctx, scopeToken)
		if err != nil {
			t.Fatalf("sut: %v", err)
		}
		if diff := cmp.Diff(domain.SignatureCheck{State: domain.SignatureUnsigned}, got); diff != "" {
			t.Fatalf("SignatureCheck mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("valid real Ed25519 signature", func(t *testing.T) {
		sut, ctrl := setUpSignatureCheck(t, scopeToken)
		sig := ctrl.keystore.Sign("releng-2026", "sha256:abc")
		ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:abc", KeyID: "releng-2026", Signature: sig}

		ctx := scope.Enter(t.Context(), scopeToken)
		got, err := sut(ctx, scopeToken)
		if err != nil {
			t.Fatalf("sut: %v", err)
		}
		want := domain.SignatureCheck{KeyID: "releng-2026", State: domain.SignatureValid}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("SignatureCheck mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("invalid signature for tampered digest", func(t *testing.T) {
		sut, ctrl := setUpSignatureCheck(t, scopeToken)
		sig := ctrl.keystore.Sign("releng-2026", "sha256:original")
		ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:tampered", KeyID: "releng-2026", Signature: sig}

		ctx := scope.Enter(t.Context(), scopeToken)
		got, err := sut(ctx, scopeToken)
		if err != nil {
			t.Fatalf("sut: %v", err)
		}
		want := domain.SignatureCheck{KeyID: "releng-2026", State: domain.SignatureInvalid}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("SignatureCheck mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("untrusted unknown signing key", func(t *testing.T) {
		sut, ctrl := setUpSignatureCheck(t, scopeToken)
		ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:abc", KeyID: "rogue-key", Signature: "AAAA"}

		ctx := scope.Enter(t.Context(), scopeToken)
		got, err := sut(ctx, scopeToken)
		if err != nil {
			t.Fatalf("sut: %v", err)
		}
		want := domain.SignatureCheck{KeyID: "rogue-key", State: domain.SignatureUntrustedKey}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("SignatureCheck mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestSignatureCheckSource_propagatesUpstreamAndKeystoreErrors(t *testing.T) {
	scopeToken := ArtifactEntityScope{}
	boom := errors.New("boom")

	t.Run("artifact source error", func(t *testing.T) {
		sut, ctrl := setUpSignatureCheck(t, scopeToken)
		ctrl.artifactErr = boom

		ctx := scope.Enter(t.Context(), scopeToken)
		if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})

	t.Run("keystore I/O error", func(t *testing.T) {
		sut, ctrl := setUpSignatureCheck(t, scopeToken)
		ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:abc", KeyID: "releng-2026", Signature: "AAAA"}
		ctrl.keystore.FailReads(boom)

		ctx := scope.Enter(t.Context(), scopeToken)
		if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})
}
