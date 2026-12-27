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

type signatureController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
	env         domain.Environment
	envErr      error
	trust       domain.TrustLevel
	trustErr    error
	keystore    *keystoretest.Controller
}

func setUpSignature(t *testing.T, scopeToken ArtifactScope) (
	source.Source[ArtifactScope, domain.PolicyVerdict],
	*signatureController,
) {
	t.Helper()
	ks, ksCtrl := keystoretest.New(t)
	ctrl := &signatureController{keystore: ksCtrl}
	sut := buildPolicyWithFx(t,
		provideSignaturePolicy(),
		fx.Supply(
			ks,
			fakesource.Producing(t, scopeToken, &ctrl.artifact, &ctrl.artifactErr),
			fakesource.Producing[GateScope](t, scopeToken.Parent, &ctrl.env, &ctrl.envErr),
			fakesource.Producing[AuthorScope](t, scopeToken.Parent, &ctrl.trust, &ctrl.trustErr),
		),
	)
	return sut, ctrl
}

func TestSignaturePolicy_verifiesRealEd25519Signature(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	sut, ctrl := setUpSignature(t, scopeToken)
	sig := ctrl.keystore.Sign("releng-2026", "sha256:abc")
	ctrl.artifact = domain.ArtifactRecord{Digest: "sha256:abc", KeyID: "releng-2026", Signature: sig}
	ctrl.env = domain.EnvProd
	ctrl.trust = domain.TrustUntrusted

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.PolicyVerdict{
		Policy: "signature",
		Passed: true,
		Reason: `verified ed25519 signature by key "releng-2026"`,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
	}
}

func TestSignaturePolicy_rejectsInvalidAndUntrustedSignatures(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}

	t.Run("tampered digest fails verification", func(t *testing.T) {
		sut, ctrl := setUpSignature(t, scopeToken)
		sig := ctrl.keystore.Sign("releng-2026", "sha256:original")
		ctrl.artifact = domain.ArtifactRecord{Digest: "sha256:tampered", KeyID: "releng-2026", Signature: sig}
		ctrl.env = domain.EnvDev

		ctx := scope.Enter(t.Context(), scopeToken)
		got, err := sut(ctx, scopeToken)
		if err != nil {
			t.Fatalf("sut: %v", err)
		}
		want := domain.PolicyVerdict{
			Policy: "signature",
			Passed: false,
			Reason: `invalid ed25519 signature for key "releng-2026"`,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("unknown signing key rejected", func(t *testing.T) {
		sut, ctrl := setUpSignature(t, scopeToken)
		ctrl.artifact = domain.ArtifactRecord{Digest: "sha256:abc", KeyID: "rogue-key", Signature: "AAAA"}
		ctrl.env = domain.EnvProd

		ctx := scope.Enter(t.Context(), scopeToken)
		got, err := sut(ctx, scopeToken)
		if err != nil {
			t.Fatalf("sut: %v", err)
		}
		want := domain.PolicyVerdict{
			Policy: "signature",
			Passed: false,
			Reason: `untrusted signing key "rogue-key"`,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestSignaturePolicy_evaluatesUnsignedArtifactsByEnvAndTrust(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	cases := []struct {
		name  string
		env   domain.Environment
		trust domain.TrustLevel
		want  domain.PolicyVerdict
	}{
		{
			name:  "unsigned blocked in prod even for maintainer",
			env:   domain.EnvProd,
			trust: domain.TrustMaintainer,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "prod requires signed artifacts"},
		},
		{
			name:  "unsigned blocked in staging for untrusted",
			env:   domain.EnvStaging,
			trust: domain.TrustUntrusted,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have untrusted)"},
		},
		{
			name:  "unsigned blocked in staging for standard",
			env:   domain.EnvStaging,
			trust: domain.TrustStandard,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have standard)"},
		},
		{
			name:  "unsigned blocked in staging for trusted",
			env:   domain.EnvStaging,
			trust: domain.TrustTrusted,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have trusted)"},
		},
		{
			name:  "unsigned allowed in staging for maintainer",
			env:   domain.EnvStaging,
			trust: domain.TrustMaintainer,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "unsigned allowed in staging"},
		},
		{
			name:  "unsigned allowed in dev for untrusted",
			env:   domain.EnvDev,
			trust: domain.TrustUntrusted,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "unsigned allowed in dev"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpSignature(t, scopeToken)
			ctrl.env = tc.env
			ctrl.trust = tc.trust

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSignaturePolicy_propagatesUpstreamAndKeystoreErrors(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	boom := errors.New("boom")
	cases := []struct {
		name        string
		artifactErr error
		envErr      error
		trustErr    error
		keystoreErr error
		wantErr     error
	}{
		{name: "artifact", artifactErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
		{name: "keystore I/O", keystoreErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpSignature(t, scopeToken)
			ctrl.artifact = domain.ArtifactRecord{Digest: "sha256:abc", KeyID: "releng-2026", Signature: "AAAA"}
			ctrl.artifactErr = tc.artifactErr
			ctrl.envErr = tc.envErr
			ctrl.trustErr = tc.trustErr
			if tc.keystoreErr != nil {
				ctrl.keystore.FailReads(tc.keystoreErr)
			}

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
